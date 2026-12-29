package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func withWorkspace(t *testing.T) string {
	t.Helper()
	ws := t.TempDir()
	oldWd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(ws); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldWd) })
	return ws
}

func TestProjectInstructionsLoadedIntoPrompt(t *testing.T) {
	ws := withWorkspace(t)
	if err := os.WriteFile(filepath.Join(ws, "AGENTS.md"), []byte("- pakai gofmt\n- jangan commit .env\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "CFCODE.md"), []byte("Selalu jawab singkat."), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := defaultConfig()
	prompt := systemPrompt(cfg, ws)
	if !strings.Contains(prompt, "pakai gofmt") || !strings.Contains(prompt, "Selalu jawab singkat.") {
		t.Fatalf("systemPrompt tidak memuat AGENTS.md/CFCODE.md: %q", prompt)
	}
	if !strings.Contains(prompt, "### AGENTS.md") || !strings.Contains(prompt, "### CFCODE.md") {
		t.Fatalf("header aturan proyek hilang: %q", prompt)
	}
}

func TestProjectInstructionsSkipsOversizeAndMissing(t *testing.T) {
	ws := withWorkspace(t)
	if got := projectInstructions(ws); got != "" {
		t.Fatalf("workspace kosong seharusnya tanpa instruksi, dapat %q", got)
	}
	big := strings.Repeat("a", maxProjectInstructionBytes+10)
	if err := os.WriteFile(filepath.Join(ws, "AGENTS.md"), []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := projectInstructions(ws); got != "" {
		t.Fatalf("file > batas harus dilewati, dapat %d byte", len(got))
	}
	// File biner (mengandung NUL) juga dilewati.
	if err := os.WriteFile(filepath.Join(ws, "AGENTS.md"), []byte("abc\x00def"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := projectInstructions(ws); got != "" {
		t.Fatalf("file biner harus dilewati, dapat %q", got)
	}
}

func TestApprovalDiffWriteFileNewAndEdit(t *testing.T) {
	ws := withWorkspace(t)
	// write_file ke file baru → semua baris '+'.
	d := approvalDiff("write_file", map[string]any{"path": "baru.txt", "content": "satu\ndua\n"})
	if !strings.Contains(d, "+satu") || !strings.Contains(d, "+dua") {
		t.Fatalf("diff file baru salah: %q", d)
	}
	if !strings.Contains(d, "--- baru.txt") || !strings.Contains(d, "+++ baru.txt") {
		t.Fatalf("header diff salah: %q", d)
	}
	// edit_file → baris lama '-' dan baris baru '+'.
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("l1\nl2\nl3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	d = approvalDiff("edit_file", map[string]any{"path": "a.txt", "old_string": "l2", "new_string": "L2"})
	if !strings.Contains(d, "-l2") || !strings.Contains(d, "+L2") {
		t.Fatalf("diff edit salah: %q", d)
	}
	if !strings.Contains(d, " l1") || !strings.Contains(d, " l3") {
		t.Fatalf("konteks baris hilang: %q", d)
	}
	// Tool non-file tidak punya diff.
	if d := approvalDiff("run_command", map[string]any{"command": "ls"}); d != "" {
		t.Fatalf("run_command seharusnya tanpa diff, dapat %q", d)
	}
}

func TestHandleCompactEndpoint(t *testing.T) {
	s := &webServer{cfg: defaultConfig(), token: "tok_test_1234567890", allowedHosts: map[string]bool{"127.0.0.1:8717": true}, pending: map[string]*pendingApproval{}}
	for i := 0; i < 12; i++ {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		s.msgs = append(s.msgs, Message{Role: role, Content: strings.Repeat("x", 40)})
	}

	// GET ditolak.
	rec := httptest.NewRecorder()
	s.handleCompact(rec, httptest.NewRequest(http.MethodGet, "/api/compact", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET harus 405, dapat %d", rec.Code)
	}

	// POST saat sibuk ditolak 409.
	s.busy = true
	rec = httptest.NewRecorder()
	s.handleCompact(rec, httptest.NewRequest(http.MethodPost, "/api/compact", nil))
	if rec.Code != http.StatusConflict {
		t.Fatalf("busy harus 409, dapat %d", rec.Code)
	}
	s.busy = false

	// POST saat idle → riwayat menyusut dan ada ringkasan.
	rec = httptest.NewRecorder()
	s.handleCompact(rec, httptest.NewRequest(http.MethodPost, "/api/compact", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST harus 200, dapat %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Compacted bool `json:"compacted"`
		Before    int  `json:"before"`
		Messages  int  `json:"messages"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.Compacted || out.Messages >= out.Before {
		t.Fatalf("compaction tidak jalan: %+v", out)
	}
	if len(s.msgs) != out.Messages {
		t.Fatalf("jumlah pesan server tidak cocok: %d vs %d", len(s.msgs), out.Messages)
	}
	found := false
	for _, m := range s.msgs {
		if isCompactionSummary(m.Content) {
			found = true
		}
	}
	if !found {
		t.Fatal("pesan ringkasan tidak ditemukan setelah compaction")
	}
}

func TestHandleConnectorsActiveToggle(t *testing.T) {
	s := newWebServer(defaultConfig(), []string{"127.0.0.1:8717"})
	if !s.connectorsActive.Load() {
		t.Fatal("default connectorsActive harus mengikuti env (true)")
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/connectors/active", strings.NewReader(`{"enabled":false}`))
	req.Header.Set("Content-Type", "application/json")
	s.handleConnectorsActive(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST harus 200, dapat %d: %s", rec.Code, rec.Body.String())
	}
	if s.connectorsActive.Load() {
		t.Fatal("connectorsActive harus false setelah enabled=false")
	}
	rec = httptest.NewRecorder()
	s.handleConnectorsActive(rec, httptest.NewRequest(http.MethodGet, "/api/connectors/active", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET harus 405, dapat %d", rec.Code)
	}
	// body rusak → 400
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/connectors/active", strings.NewReader(`{bukan json`))
	req.Header.Set("Content-Type", "application/json")
	s.handleConnectorsActive(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("body rusak harus 400, dapat %d", rec.Code)
	}
}

func TestPlanModeEndpointAndPrompt(t *testing.T) {
	defer setPlanMode(false)
	s := newWebServer(defaultConfig(), []string{"127.0.0.1:8717"})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/plan-mode", strings.NewReader(`{"enabled":true}`))
	req.Header.Set("Content-Type", "application/json")
	s.handlePlanMode(rec, req)
	if rec.Code != http.StatusOK || !planModeEnabled() {
		t.Fatalf("plan mode tidak aktif: kode %d body %s", rec.Code, rec.Body.String())
	}
	ws := withWorkspace(t)
	if p := systemPrompt(defaultConfig(), ws); !strings.Contains(p, "MODE RENCANA AKTIF") {
		t.Fatalf("systemPrompt tanpa blok mode rencana: %q", p[:120])
	}
	// tool tulis harus dianggap bukan read-only → guard approver memblokir.
	if isReadOnlyTool("write_file") || isReadOnlyTool("run_command") || !isReadOnlyTool("read_file") {
		t.Fatal("klasifikasi read-only tool salah")
	}
	rec = httptest.NewRecorder()
	s.handlePlanMode(rec, httptest.NewRequest(http.MethodGet, "/api/plan-mode", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET harus 405, dapat %d", rec.Code)
	}
	setPlanMode(false)
	if p := systemPrompt(defaultConfig(), ws); strings.Contains(p, "MODE RENCANA AKTIF") {
		t.Fatal("blok mode rencana masih ada setelah dimatikan")
	}
}

func TestHandleFileIndex(t *testing.T) {
	ws := withWorkspace(t)
	if err := os.MkdirAll(filepath.Join(ws, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "src", "app.go"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(ws, "node_modules", "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "node_modules", "x", "index.js"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := newWebServer(defaultConfig(), []string{"127.0.0.1:8717"})
	rec := httptest.NewRecorder()
	s.handleFileIndex(rec, httptest.NewRequest(http.MethodGet, "/api/files/index?q=app", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("kode %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Files []string `json:"files"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range out.Files {
		if f == "src/app.go" {
			found = true
		}
		if strings.Contains(f, "node_modules") {
			t.Fatalf("node_modules harus dilewati: %v", out.Files)
		}
	}
	if !found {
		t.Fatalf("src/app.go tidak ditemukan: %v", out.Files)
	}
	rec = httptest.NewRecorder()
	s.handleFileIndex(rec, httptest.NewRequest(http.MethodPost, "/api/files/index", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST harus 405, dapat %d", rec.Code)
	}
}

func TestHandleShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("butuh shell unix")
	}
	_ = withWorkspace(t)
	s := newWebServer(defaultConfig(), []string{"127.0.0.1:8717"})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/shell", strings.NewReader(`{"command":"echo halo-shell"}`))
	req.Header.Set("Content-Type", "application/json")
	s.handleShell(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("kode %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		OK     bool   `json:"ok"`
		Output string `json:"output"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.OK || !strings.Contains(out.Output, "halo-shell") {
		t.Fatalf("output shell salah: %+v", out)
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/shell", strings.NewReader(`{"command":"  "}`))
	req.Header.Set("Content-Type", "application/json")
	s.handleShell(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("command kosong harus 400, dapat %d", rec.Code)
	}
}

func TestHandlePermissionModeClearsApproveAlways(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s := newWebServer(defaultConfig(), []string{"127.0.0.1:8717"})
	s.approveAlways = true
	post := func(mode string) (int, string) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/permission-mode", strings.NewReader(`{"mode":"`+mode+`"}`))
		req.Header.Set("Content-Type", "application/json")
		s.handlePermissionMode(rec, req)
		return rec.Code, rec.Body.String()
	}
	if code, body := post("full"); code != 200 {
		t.Fatalf("full: %d %s", code, body)
	}
	s.mu.Lock()
	cfg := s.cfg
	aa := s.approveAlways
	s.mu.Unlock()
	if !cfg.AutoApprove || !cfg.FullAccess {
		t.Fatalf("mode full tidak diterapkan: %+v", cfg)
	}
	// mode ask harus mencabut approve_always sesi + auto_approve + full_access
	if code, body := post("ask"); code != 200 {
		t.Fatalf("ask: %d %s", code, body)
	}
	s.mu.Lock()
	cfg = s.cfg
	aa = s.approveAlways
	s.mu.Unlock()
	if cfg.AutoApprove || cfg.FullAccess || aa {
		t.Fatalf("mode ask tidak bersih: auto=%v full=%v approveAlways=%v", cfg.AutoApprove, cfg.FullAccess, aa)
	}
	if code, _ := post("bogus"); code != 400 {
		t.Fatalf("mode tidak valid harus 400, dapat %d", code)
	}
	rec := httptest.NewRecorder()
	s.handlePermissionMode(rec, httptest.NewRequest(http.MethodGet, "/api/permission-mode", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET harus 405, dapat %d", rec.Code)
	}
}

func TestDangerousShellCommandAndConfirmGate(t *testing.T) {
	for _, c := range []string{"rm -rf /tmp/x", "sudo ls", "dd if=/dev/zero of=x", "mkfs.ext4 /dev/sda", "shutdown -h now"} {
		if !dangerousShellCommand(c) {
			t.Fatalf("seharusnya terdeteksi berisiko: %s", c)
		}
	}
	for _, c := range []string{"ls -la", "echo rm", "git status", "npm test"} {
		if dangerousShellCommand(c) {
			t.Fatalf("tidak boleh dianggap berisiko: %s", c)
		}
	}
	s := newWebServer(defaultConfig(), []string{"127.0.0.1:8717"})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/shell", strings.NewReader(`{"command":"rm -rf /tmp/tidak-ada-xyz"}`))
	req.Header.Set("Content-Type", "application/json")
	s.handleShell(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "need_confirm") {
		t.Fatalf("perintah berbahaya tanpa confirm harus 400 need_confirm: %d %s", rec.Code, rec.Body.String())
	}
}

func TestResolveResumeFlagContinue(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir, err := sessionDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	oldP := filepath.Join(dir, "session-20260101-000000-aaaaaa.json")
	newP := filepath.Join(dir, "session-20260102-000000-bbbbbb.json")
	for _, p := range []string{oldP, newP} {
		if err := os.WriteFile(p, []byte(`{"messages":[]}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	oldT := time.Now().Add(-2 * time.Hour)
	_ = os.Chtimes(oldP, oldT, oldT)
	got, err := resolveResumeFlag("c")
	if err != nil {
		t.Fatal(err)
	}
	if got != filepath.Base(newP) {
		t.Fatalf("-c harus memilih sesi terbaru, dapat %q", got)
	}
}
