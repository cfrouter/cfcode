package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// runGit menjalankan git di root workspace tanpa shell, timeout 20 detik.
// core.fsmonitor selalu dimatikan: hook fsmonitor dari .git/config repo mana pun
// bisa menjalankan perintah saat git status/diff dipanggil otomatis oleh UI.
func runGit(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	full := append([]string{"-c", "core.fsmonitor=false", "-c", "core.untrackedCache=false"}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Dir = workspaceRoot()
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	return trimUTF8(string(out), 256<<10), err
}

func trimUTF8(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "\n… (dipotong)"
}

type gitEntry struct {
	Path   string `json:"path"`
	Status string `json:"status"`
	Staged bool   `json:"staged"`
}

// handleGitStatus: GET → branch + daftar file berubah (git status --porcelain).
func (s *webServer) handleGitStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan GET"})
		return
	}
	out, err := runGit("status", "--porcelain=v1", "-z", "-b")
	if err != nil {
		writeJSON(w, 200, map[string]any{"available": false, "error": strings.TrimSpace(out)})
		return
	}
	branch := ""
	files := []gitEntry{}
	entries := strings.Split(out, "\x00")
	for i := 0; i < len(entries); i++ {
		line := entries[i]
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "## ") {
			branch = strings.TrimSpace(strings.TrimPrefix(line, "## "))
			continue
		}
		if len(line) < 4 {
			continue
		}
		x, y := line[0], line[1]
		// -z tidak meng-quote path (spasi/non-ASCII aman); untuk rename/copy
		// ada entri path asal sebagai elemen berikutnya.
		path := line[3:]
		if (x == 'R' || x == 'C') && i+1 < len(entries) {
			i++
		}
		status := strings.TrimSpace(string(x) + string(y))
		if status == "" {
			status = "?"
		}
		files = append(files, gitEntry{Path: path, Status: status, Staged: x != ' ' && x != '?'})
	}
	writeJSON(w, 200, map[string]any{"available": true, "branch": branch, "files": files, "repo": workspaceRoot()})
}

// handleGitDiff: GET ?path=&staged=1 → unified diff satu file (file untracked
// ditampilkan sebagai diff baru via --no-index /dev/null).
func (s *webServer) handleGitDiff(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan GET"})
		return
	}
	path := strings.TrimSpace(r.URL.Query().Get("path"))
	if path == "" {
		writeJSON(w, 400, map[string]any{"error": "path kosong"})
		return
	}
	rel, rerr := gitRelPath(path)
	if rerr != nil {
		writeJSON(w, 403, map[string]any{"error": rerr.Error()})
		return
	}
	staged := r.URL.Query().Get("staged") == "1"
	args := []string{"diff", "--no-ext-diff", "--no-textconv"}
	if staged {
		args = append(args, "--cached")
	}
	args = append(args, "--", rel)
	out, _ := runGit(args...)
	if strings.TrimSpace(out) == "" && !staged {
		// Hanya file yang belum dilacak git yang ditampilkan sebagai diff baru.
		// File tracked yang bersih memang tidak punya diff.
		if _, lerr := runGit("ls-files", "--error-unmatch", "--", rel); lerr != nil {
			if full, err := resolvePath(rel); err == nil {
				if _, statErr := os.Stat(full); statErr == nil {
					out, _ = runGit("diff", "--no-index", "--no-ext-diff", "--no-textconv", "--", os.DevNull, rel)
				}
			}
		}
	}
	writeJSON(w, 200, map[string]any{"path": path, "staged": staged, "diff": out})
}

// gitRelPath memvalidasi path endpoint git: harus di dalam workspace (kecuali
// mode Akses penuh) dan mengembalikan path relatif terhadap root workspace.
func gitRelPath(raw string) (string, error) {
	full, err := resolvePath(raw)
	if err != nil {
		return "", err
	}
	root := workspaceRoot()
	rel, err := filepath.Rel(root, full)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", errors.New("path di luar workspace")
	}
	return rel, nil
}

// handleGitStage: POST {path, unstage?} → git add / git restore --staged.
func (s *webServer) handleGitStage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan POST"})
		return
	}
	var body struct {
		Path    string `json:"path"`
		Unstage bool   `json:"unstage"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil {
		writeJSON(w, 400, map[string]any{"error": "body JSON tidak valid"})
		return
	}
	path := strings.TrimSpace(body.Path)
	if path == "" {
		writeJSON(w, 400, map[string]any{"error": "path kosong"})
		return
	}
	rel, rerr := gitRelPath(path)
	if rerr != nil {
		writeJSON(w, 403, map[string]any{"error": rerr.Error()})
		return
	}
	var out string
	var err error
	if body.Unstage {
		out, err = runGit("restore", "--staged", "--", rel)
		if err != nil {
			// Repo tanpa commit (belum ada HEAD): restore --staged gagal.
			out, err = runGit("rm", "--cached", "-q", "--", rel)
		}
	} else {
		out, err = runGit("add", "--", rel)
	}
	if err != nil {
		writeJSON(w, 400, map[string]any{"error": strings.TrimSpace(out)})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// handleGitCommit: POST {message} → git commit -m (hanya perubahan ter-stage).
func (s *webServer) handleGitCommit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan POST"})
		return
	}
	var body struct {
		Message string `json:"message"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, 400, map[string]any{"error": "body JSON tidak valid"})
		return
	}
	msg := strings.TrimSpace(body.Message)
	if msg == "" {
		writeJSON(w, 400, map[string]any{"error": "pesan commit kosong"})
		return
	}
	out, err := runGit("commit", "-m", msg)
	if err != nil {
		writeJSON(w, 400, map[string]any{"error": strings.TrimSpace(out)})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "output": strings.TrimSpace(out)})
}

// handleImportMCP: POST → impor definisi MCP server dari config Claude Code
// (~/.claude.json) dan Codex (~/.codex/config.toml) ke connectors, tanpa
// menimpa server dengan nama yang sudah ada.
func (s *webServer) handleImportMCP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan POST"})
		return
	}
	found := map[string]mcpServerConfig{}
	home, _ := os.UserHomeDir()
	// Claude Code: ~/.claude.json { mcpServers: { name: {command, args} } }
	if home != "" {
		if b, err := os.ReadFile(filepath.Join(home, ".claude.json")); err == nil {
			var doc struct {
				MCPServers map[string]struct {
					Command string   `json:"command"`
					Args    []string `json:"args"`
				} `json:"mcpServers"`
			}
			if json.Unmarshal(b, &doc) == nil {
				for name, sv := range doc.MCPServers {
					if strings.TrimSpace(sv.Command) == "" || strings.TrimSpace(name) == "" {
						continue
					}
					found["claude:"+name] = mcpServerConfig{Name: name, Command: sv.Command, Args: sv.Args, Enabled: true}
				}
			}
		}
	}
	// Codex: ~/.codex/config.toml [mcp_servers.<name>] command/args
	if home != "" {
		if b, err := os.ReadFile(filepath.Join(home, ".codex", "config.toml")); err == nil {
			cur := ""
			lines := strings.Split(string(b), "\n")
			for li := 0; li < len(lines); li++ {
				line := strings.TrimSpace(lines[li])
				if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
					sec := strings.Trim(line, "[]")
					if strings.HasPrefix(sec, "mcp_servers.") {
						cur = strings.TrimPrefix(sec, "mcp_servers.")
						cur = strings.Trim(cur, `"'`)
					} else {
						cur = ""
					}
					continue
				}
				if cur == "" {
					continue
				}
				if strings.HasPrefix(line, "command") {
					if v := tomlStringValue(line); v != "" {
						sv := found["codex:"+cur]
						sv.Name = cur
						sv.Command = v
						if !sv.Enabled {
							sv.Enabled = true
						}
						found["codex:"+cur] = sv
					}
				} else if strings.HasPrefix(line, "args") {
					sv := found["codex:"+cur]
					sv.Name = cur
					// Array TOML boleh multi-baris: kumpulkan sampai ']' penutup.
					if i := strings.Index(line, "["); i >= 0 && !strings.Contains(line[i:], "]") {
						var sb strings.Builder
						sb.WriteString(line[i+1:])
						for li+1 < len(lines) {
							li++
							nx := strings.TrimSpace(lines[li])
							if j := strings.Index(nx, "]"); j >= 0 {
								sb.WriteString(" " + nx[:j])
								break
							}
							sb.WriteString(" " + nx)
						}
						sv.Args = tomlStringArray("[ " + sb.String() + " ]")
					} else {
						sv.Args = tomlStringArray(line)
					}
					found["codex:"+cur] = sv
				}
			}
		}
	}
	cc, err := loadConnectors()
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	existing := map[string]bool{}
	for _, sv := range cc.MCP.Servers {
		existing[sv.Name] = true
	}
	imported := []string{}
	// Urut stabil: claude dulu, lalu codex; nama yang sama lintas sumber hanya
	// diimpor sekali (sumber pertama menang).
	keys := make([]string, 0, len(found))
	for k := range found {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		ci, cj := strings.HasPrefix(keys[i], "claude:"), strings.HasPrefix(keys[j], "claude:")
		if ci != cj {
			return ci
		}
		return keys[i] < keys[j]
	})
	for _, k := range keys {
		sv := found[k]
		if existing[sv.Name] || strings.TrimSpace(sv.Command) == "" {
			continue
		}
		if len(cc.MCP.Servers) >= 20 {
			break
		}
		cc.MCP.Servers = append(cc.MCP.Servers, sv)
		existing[sv.Name] = true
		imported = append(imported, sv.Name)
	}
	if len(imported) > 0 {
		if err := saveConnectors(cc); err != nil {
			writeJSON(w, 500, map[string]any{"error": err.Error()})
			return
		}
		go func() { _ = refreshMCPToolsForCurrent() }()
	}
	writeJSON(w, 200, map[string]any{"ok": true, "imported": imported, "found": len(found)})
}

func tomlStringValue(line string) string {
	i := strings.Index(line, "=")
	if i < 0 {
		return ""
	}
	v := strings.TrimSpace(line[i+1:])
	if j := strings.Index(v, " #"); j >= 0 {
		v = strings.TrimSpace(v[:j])
	}
	v = strings.Trim(v, `"'`)
	return v
}

func tomlStringArray(line string) []string {
	i := strings.Index(line, "[")
	j := strings.LastIndex(line, "]")
	if i < 0 || j <= i {
		return nil
	}
	inner := line[i+1 : j]
	var out []string
	for _, part := range strings.Split(inner, ",") {
		p := strings.TrimSpace(part)
		p = strings.Trim(p, `"'`)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}
