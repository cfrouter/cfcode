package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
