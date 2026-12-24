package main

// Sistem plugin sederhana: plugin adalah folder berisi plugin.json +
// file (md/json/sh) di ~/.cfcode/plugins/. Plugin bisa menambah:
//   - "commands": perintah slash baru (/review, /test, ...) yang mengirim prompt
//   - "skills":   dokumen instruksi (md) yang disuntikkan ke system prompt
//   - "tools":    skrip yang dijalankan model lewat tool plugin_<plugin>_<tool>
// Semua plugin dibaca dari disk saat runtime (tanpa rebuild), dan hanya folder
// milik user sendiri.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

type pluginTool struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Script      string `json:"script"` // path relatif terhadap folder plugin
}

type pluginCommand struct {
	Name        string `json:"name"` // tanpa slash
	Description string `json:"description"`
	Prompt      string `json:"prompt"`
}

type pluginSkill struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	File        string `json:"file"`
}

type pluginManifest struct {
	Name        string          `json:"name"`
	Version     string          `json:"version"`
	Description string          `json:"description"`
	Author      string          `json:"author"`
	Enabled     *bool           `json:"enabled"`
	Skills      []pluginSkill   `json:"skills"`
	Commands    []pluginCommand `json:"commands"`
	Tools       []pluginTool    `json:"tools"`
}

type loadedPlugin struct {
	Dir      string
	Manifest pluginManifest
	Enabled  bool
	Error    string
}

var (
	pluginsMu sync.RWMutex
	plugins   []loadedPlugin
)

func pluginsDir() (string, error) {
	d, err := userConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "plugins"), nil
}

// builtinPluginDocs adalah contoh plugin bawaan (dibuat sekali bila folder kosong).
const builtinReviewManifest = `{
  "name": "review",
  "version": "1.0.0",
  "description": "Review kode cepat sebelum commit",
  "author": "CFrouter",
  "commands": [
    { "name": "review", "description": "Review perubahan git terakhir", "prompt": "Review perubahan terakhir di workspace ini: jalankan git diff (atau baca file terkait), cari bug, risiko keamanan, dan inkonsistensi. Laporkan per file dengan severity, lalu sarankan patch singkat." }
  ],
  "skills": [
    { "name": "review-gaya", "description": "Gaya laporan review", "file": "review-style.md" }
  ]
}
`
const builtinReviewStyle = `# Gaya laporan review

- Ringkas: satu temuan satu baris, urut severity (kritikal → info).
- Setiap temuan: file:baris, masalah, dampak nyata, saran fix.
- Jangan menulis ulang seluruh file; tunjukkan diff minimal.
- Akhiri dengan "Siap commit?" bila tidak ada temuan kritikal.
`

// ensureBuiltinPlugins membuat contoh plugin review bila folder plugin kosong.
func ensureBuiltinPlugins() {
	dir, err := pluginsDir()
	if err != nil {
		return
	}
	if entries, err := os.ReadDir(dir); err == nil {
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			b, rerr := os.ReadFile(filepath.Join(dir, e.Name(), "plugin.json"))
			var m pluginManifest
			if rerr == nil && json.Unmarshal(b, &m) == nil && strings.TrimSpace(m.Name) != "" {
				return
			}
		}
	}
	// Create in the reserved review folder when absent/empty. If a user has an
	// invalid review manifest, preserve it and use a separate fallback folder.
	reviewDir := filepath.Join(dir, "review")
	if b, err := os.ReadFile(filepath.Join(reviewDir, "plugin.json")); err == nil {
		var m pluginManifest
		if json.Unmarshal(b, &m) != nil || strings.TrimSpace(m.Name) == "" {
			reviewDir = filepath.Join(dir, "cfcode-review")
		}
	}
	if err := os.MkdirAll(reviewDir, 0o700); err != nil {
		return
	}
	manifestPath := filepath.Join(reviewDir, "plugin.json")
	if _, err := os.Stat(manifestPath); os.IsNotExist(err) {
		_ = os.WriteFile(manifestPath, []byte(builtinReviewManifest), 0o600)
	}
	stylePath := filepath.Join(reviewDir, "review-style.md")
	if _, err := os.Stat(stylePath); os.IsNotExist(err) {
		_ = os.WriteFile(stylePath, []byte(builtinReviewStyle), 0o600)
	}
}

// reloadPlugins membaca ulang semua plugin dari disk.
func reloadPlugins() ([]loadedPlugin, error) {
	dir, err := pluginsDir()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			pluginsMu.Lock()
			plugins = nil
			pluginsMu.Unlock()
			return nil, nil
		}
		return nil, err
	}
	var out []loadedPlugin
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		full := filepath.Join(dir, e.Name())
		lp := loadedPlugin{Dir: full, Enabled: true}
		lp.Manifest.Name = e.Name()
		b, err := os.ReadFile(filepath.Join(full, "plugin.json"))
		if err != nil {
			lp.Error = "plugin.json tidak ada"
			out = append(out, lp)
			continue
		}
		if err := json.Unmarshal(b, &lp.Manifest); err != nil {
			lp.Error = "plugin.json tidak valid: " + err.Error()
			out = append(out, lp)
			continue
		}
		if lp.Manifest.Name == "" {
			lp.Manifest.Name = e.Name()
		}
		if lp.Manifest.Enabled != nil {
			lp.Enabled = *lp.Manifest.Enabled
		}
		out = append(out, lp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Manifest.Name < out[j].Manifest.Name })
	pluginsMu.Lock()
	plugins = out
	pluginsMu.Unlock()
	return out, nil
}

var (
	pluginsSigMu sync.Mutex
	pluginsSig   string
)

// pluginsSignature merangkum nama+mtime+size plugin.json dan file di dalam
// tiap folder plugin; berubah kalau ada file ditambah/diedit/dihapus.
func pluginsSignature() string {
	dir, err := pluginsDir()
	if err != nil {
		return ""
	}
	// Sertakan direktori plugin di signature: bila HOME/dir berubah (mis. antar
	// test atau antar user), cache plugin lama tidak boleh dipakai.
	var sb strings.Builder
	sb.WriteString("dir:" + dir + ";")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return sb.String()
	}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if st, err := os.Stat(filepath.Join(dir, e.Name(), "plugin.json")); err == nil {
			fmt.Fprintf(&sb, "%s|%d|%d;", e.Name(), st.ModTime().UnixNano(), st.Size())
		}
		if sub, err := os.ReadDir(filepath.Join(dir, e.Name())); err == nil {
			for _, f := range sub {
				if f.IsDir() {
					continue
				}
				if st, err := f.Info(); err == nil {
					fmt.Fprintf(&sb, "%s|%d|%d;", f.Name(), st.ModTime().UnixNano(), st.Size())
				}
			}
		}
	}
	return sb.String()
}

// refreshPlugins memuat ulang plugin bila isi folder berubah (edit plugin.json,
// tambah/hapus skill) tanpa perlu restart cfcode.
func refreshPlugins() {
	sig := pluginsSignature()
	pluginsSigMu.Lock()
	same := sig == pluginsSig
	pluginsSigMu.Unlock()
	if same {
		return
	}
	if _, err := reloadPlugins(); err == nil {
		pluginsSigMu.Lock()
		pluginsSig = sig
		pluginsSigMu.Unlock()
	}
}

func currentPlugins() []loadedPlugin {
	refreshPlugins()
	pluginsMu.RLock()
	defer pluginsMu.RUnlock()
	out := make([]loadedPlugin, len(plugins))
	copy(out, plugins)
	return out
}

// setPluginEnabled mengubah field enabled di plugin.json. `name` cocok dengan
// nama folder plugin dulu (unik), lalu fallback ke nama manifest.
func setPluginEnabled(name string, enabled bool) error {
	list := currentPlugins()
	pick := -1
	for i, p := range list {
		if filepath.Base(p.Dir) == name {
			pick = i
			break
		}
	}
	if pick < 0 {
		for i, p := range list {
			if p.Manifest.Name == name {
				pick = i
				break
			}
		}
	}
	for i, p := range list {
		if i != pick {
			continue
		}
		path := filepath.Join(p.Dir, "plugin.json")
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var raw map[string]any
		if err := json.Unmarshal(b, &raw); err != nil {
			return err
		}
		raw["enabled"] = enabled
		out, err := json.MarshalIndent(raw, "", "  ")
		if err != nil {
			return err
		}
		if err := atomicWrite(path, append(out, '\n')); err != nil {
			return err
		}
		_, err = reloadPlugins()
		return err
	}
	return fmt.Errorf("plugin %s tidak ditemukan", name)
}

func resolvePluginFile(pluginDir, file string) (string, error) {
	root, err := filepath.EvalSymlinks(pluginDir)
	if err != nil {
		return "", err
	}
	candidate := filepath.Join(root, filepath.Base(file))
	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", err
	}
	if !withinRoot(root, resolved) {
		return "", fmt.Errorf("file plugin keluar dari direktori plugin")
	}
	st, err := os.Stat(resolved)
	if err != nil || !st.Mode().IsRegular() {
		return "", fmt.Errorf("file plugin bukan file biasa")
	}
	return resolved, nil
}

// pluginPromptBlock menyusun bagian system prompt dari skill plugin aktif.
func pluginPromptBlock() string {
	var sb strings.Builder
	for _, p := range currentPlugins() {
		if !p.Enabled || p.Error != "" {
			continue
		}
		for _, sk := range p.Manifest.Skills {
			path, err := resolvePluginFile(p.Dir, sk.File)
			if err != nil {
				continue
			}
			b, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			name := sk.Name
			if name == "" {
				name = strings.TrimSuffix(filepath.Base(sk.File), filepath.Ext(sk.File))
			}
			fmt.Fprintf(&sb, "\n### Skill plugin: %s (%s)\n%s\n", name, p.Manifest.Name, strings.TrimSpace(string(b)))
		}
	}
	return sb.String()
}

// pluginCommands mengembalikan peta nama perintah (tanpa slash) → prompt.
func pluginCommands() map[string]pluginCommand {
	out := map[string]pluginCommand{}
	for _, p := range currentPlugins() {
		if !p.Enabled || p.Error != "" {
			continue
		}
		for _, c := range p.Manifest.Commands {
			name := strings.TrimPrefix(strings.TrimSpace(c.Name), "/")
			if name == "" {
				continue
			}
			if _, exists := out[name]; exists {
				continue // plugin pertama menang (urut nama)
			}
			out[name] = c
		}
	}
	return out
}

// pluginToolSpecs mengubah tool plugin aktif menjadi toolSpec untuk agent.
func pluginToolSpecs() []toolSpec {
	var out []toolSpec
	seen := map[string]bool{}
	for _, p := range currentPlugins() {
		if !p.Enabled || p.Error != "" {
			continue
		}
		for _, t := range p.Manifest.Tools {
			if t.Name == "" || t.Script == "" {
				continue
			}
			script, err := resolvePluginFile(p.Dir, t.Script)
			if err != nil {
				continue
			}
			name := "plugin_" + sanitizeToolName(p.Manifest.Name) + "_" + sanitizeToolName(t.Name)
			if seen[name] {
				// Nama bentrok antar plugin: jangan pernah mengeksekusi skrip yang salah.
				continue
			}
			seen[name] = true
			out = append(out, toolSpec{
				name:        name,
				description: t.Description + " (plugin " + p.Manifest.Name + ")",
				readOnly:    false,
				params: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"input": map[string]any{"type": "string", "description": "Teks masukan untuk skrip plugin (dikirim lewat stdin)"},
					},
				},
				scriptPath: script,
			})
		}
	}
	return out
}

// scaffoldPlugin membuat folder plugin baru di ~/.cfcode/plugins/<name>/
// berisi manifest lengkap + contoh skill + contoh tool + README,
// supaya user langsung dapat contoh yang bisa diedit (bukan folder kosong).
func scaffoldPlugin(userProvided string) (string, string, error) {
	dir, err := pluginsDir()
	if err != nil {
		return "", "", err
	}
	base := "my-plugin"
	if t := strings.TrimSpace(userProvided); t != "" {
		if s := sanitizeToolName(t); s != "unnamed" {
			base = s
		}
	}
	// Batasi panjang nama supaya tidak melebihi batas nama file OS (ENAMETOOLONG).
	const maxPluginName = 64
	if len(base) > maxPluginName {
		base = strings.Trim(base[:maxPluginName], "-")
		if base == "" {
			base = "my-plugin"
		}
	}
	name := base
	chosen := ""
	for i := 2; i < 10000; i++ {
		candidate := name
		if i > 2 {
			candidate = fmt.Sprintf("%s-%d", base, i-1)
		}
		if _, statErr := os.Stat(filepath.Join(dir, candidate)); os.IsNotExist(statErr) {
			chosen = candidate
			break
		}
	}
	if chosen == "" {
		return "", "", fmt.Errorf("tidak menemukan nama folder plugin yang bebas untuk %s", base)
	}
	name = chosen
	pluginDir := filepath.Join(dir, name)
	if err := os.MkdirAll(pluginDir, 0o700); err != nil {
		return "", "", err
	}
	manifest := fmt.Sprintf(`{
  "name": %q,
  "version": "0.1.0",
  "description": "Plugin cfcode baru — ubah deskripsi ini",
  "author": "user",
  "commands": [
    { "name": "halo", "description": "Contoh perintah plugin", "prompt": "Sapa user dan jelaskan isi workspace ini secara singkat." }
  ],
  "skills": [
    { "name": "gaya", "description": "Instruksi yang disuntikkan ke agent selama plugin aktif", "file": "gaya.md" }
  ],
  "tools": [
    { "name": "echo", "description": "Kirim teks dan balas salinannya (contoh skrip tool)", "script": "echo.py" }
  ]
}
`, name)
	skill := `# Gaya plugin contoh

- Teks file ini disuntikkan ke system prompt selama plugin aktif.
- Ganti isinya dengan instruksi yang Anda mau (gaya laporan, aturan khusus, dsb).
- Untuk menonaktifkan: hapus entry di "skills" di plugin.json.
`
	tool := `#!/usr/bin/env python3
# Tool contoh cfcode: menerima input dari stdin (argumen "input" dari model)
# dan mencetaknya kembali dengan prefix. Ubah main() sesuai kebutuhan Anda.
import sys


def main() -> None:
    text = sys.stdin.read().strip()
    print("[echo] " + (text if text else "(kosong)"))


if __name__ == "__main__":
    main()
`
	readme := fmt.Sprintf(`# %s

Plugin cfcode Anda. Folder ini dibaca otomatis saat cfcode berjalan — edit dan
langsung terpakai (tombol "Muat ulang" di halaman Plugin untuk memaksa).

## Isi
- plugin.json — manifest: commands, skills, tools
- gaya.md — skill contoh (disuntikkan ke system prompt)
- echo.py — tool contoh (dipanggil model sebagai plugin_%s_echo, input lewat stdin)

## Cara menambah
- Perintah slash: tambah entry di "commands" di plugin.json → muncul /nama di chat.
- Skill: buat file .md baru lalu daftarkan di "skills".
- Tool: buat skrip (.py/.js/.sh; Windows .ps1) lalu daftarkan di "tools".

Detail lengkap: https://github.com/cfrouter/cfcode/blob/main/docs/plugins.md
`, name, sanitizeToolName(name))
	for f, content := range map[string]string{
		"plugin.json": manifest,
		"gaya.md":     skill,
		"echo.py":     tool,
		"README.md":   readme,
	} {
		mode := os.FileMode(0o600)
		if strings.HasSuffix(f, ".py") {
			mode = 0o700
		}
		if err := os.WriteFile(filepath.Join(pluginDir, f), []byte(content), mode); err != nil {
			return "", "", err
		}
	}
	_, _ = reloadPlugins()
	return name, pluginDir, nil
}

func sanitizeToolName(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else if r >= 'A' && r <= 'Z' {
			b.WriteRune(r + 32)
		} else {
			b.WriteRune('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "unnamed"
	}
	return out
}
