package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitHandlersStatusDiffStageCommit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git tidak tersedia")
	}
	ws := withWorkspace(t)
	t.Setenv("HOME", t.TempDir())
	if _, err := runGit("init", "-q"); err != nil {
		t.Fatalf("git init: %v", err)
	}
	_, _ = runGit("config", "user.email", "t@example.com")
	_, _ = runGit("config", "user.name", "tester")
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("satu\ndua\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := newWebServer(defaultConfig(), []string{"127.0.0.1:8717"})

	// status: 1 file untracked
	rec := httptest.NewRecorder()
	s.handleGitStatus(rec, httptest.NewRequest(http.MethodGet, "/api/git/status", nil))
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var st struct {
		Available bool       `json:"available"`
		Files     []gitEntry `json:"files"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if !st.Available || len(st.Files) != 1 || st.Files[0].Path != "a.txt" {
		t.Fatalf("status salah: %+v", st)
	}

	// diff file untracked → tampil sebagai file baru
	rec = httptest.NewRecorder()
	s.handleGitDiff(rec, httptest.NewRequest(http.MethodGet, "/api/git/diff?path=a.txt", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "+satu") {
		t.Fatalf("diff untracked salah: %d %s", rec.Code, rec.Body.String()[:200])
	}

	// stage
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/git/stage", strings.NewReader(`{"path":"a.txt"}`))
	req.Header.Set("Content-Type", "application/json")
	s.handleGitStage(rec, req)
	if rec.Code != 200 {
		t.Fatalf("stage %d: %s", rec.Code, rec.Body.String())
	}

	// commit kosong ditolak
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/git/commit", strings.NewReader(`{"message":"  "}`))
	req.Header.Set("Content-Type", "application/json")
	s.handleGitCommit(rec, req)
	if rec.Code != 400 {
		t.Fatalf("commit kosong harus 400, dapat %d", rec.Code)
	}

	// commit
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/git/commit", strings.NewReader(`{"message":"tambah a.txt"}`))
	req.Header.Set("Content-Type", "application/json")
	s.handleGitCommit(rec, req)
	if rec.Code != 200 {
		t.Fatalf("commit %d: %s", rec.Code, rec.Body.String())
	}

	// status bersih
	rec = httptest.NewRecorder()
	s.handleGitStatus(rec, httptest.NewRequest(http.MethodGet, "/api/git/status", nil))
	out := rec.Body.String()
	if !strings.Contains(out, `"files":[]`) {
		t.Fatalf("working tree harus bersih setelah commit: %s", out[:200])
	}
}

func TestImportMCPFromClaudeConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	claude := map[string]any{
		"mcpServers": map[string]any{
			"demo": map[string]any{"command": "npx", "args": []string{"-y", "demo-mcp"}},
		},
	}
	b, _ := json.Marshal(claude)
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	s := newWebServer(defaultConfig(), []string{"127.0.0.1:8717"})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/connectors/import-mcp", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	s.handleImportMCP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("import %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"demo"`) {
		t.Fatalf("demo tidak terimpor: %s", rec.Body.String())
	}
	cc, err := loadConnectors()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, sv := range cc.MCP.Servers {
		if sv.Name == "demo" && sv.Command == "npx" && len(sv.Args) == 2 {
			found = true
		}
	}
	if !found {
		t.Fatalf("server demo tidak tersimpan di connectors: %+v", cc.MCP.Servers)
	}
	// impor kedua kali tidak menduplikasi
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/connectors/import-mcp", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	s.handleImportMCP(rec, req)
	cc, _ = loadConnectors()
	n := 0
	for _, sv := range cc.MCP.Servers {
		if sv.Name == "demo" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("duplikat server demo: %d", n)
	}
}

func TestTomlHelpersForCodexConfig(t *testing.T) {
	if got := tomlStringValue(`command = "uvx" # komentar`); got != "uvx" {
		t.Fatalf("tomlStringValue = %q", got)
	}
	arr := tomlStringArray(`args = ["-y", "server-fs", "/tmp"]`)
	if len(arr) != 3 || arr[1] != "server-fs" {
		t.Fatalf("tomlStringArray = %v", arr)
	}
}
