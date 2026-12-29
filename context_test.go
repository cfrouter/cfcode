package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEstimateTokens(t *testing.T) {
	msgs := []Message{{Role: "user", Content: strings.Repeat("a", 400)}}
	got := estimateTokens(msgs)
	if got < 90 || got > 110 {
		t.Fatalf("estimateTokens=%d mau ~100", got)
	}
}

func TestCompactMessagesKeepsSystemAndTail(t *testing.T) {
	msgs := []Message{
		{Role: "system", Content: "SYS"},
		{Role: "user", Content: "pesan lama satu"},
		{Role: "assistant", Content: "jawaban lama"},
		{Role: "user", Content: "pesan kedua"},
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "1", Function: ToolFunction{Name: "read_file", Arguments: "{}"}}}},
		{Role: "tool", ToolCallID: "1", Name: "read_file", Content: "isi file"},
		{Role: "assistant", Content: "hasil baca"},
		{Role: "user", Content: "pesan terakhir 1"},
		{Role: "assistant", Content: "balasan terakhir"},
		{Role: "user", Content: "pesan terakhir 2"},
	}
	out, ok := compactMessages(msgs, 6)
	if !ok {
		t.Fatal("harus berhasil diringkas")
	}
	if out[0].Role != "system" || out[0].Content != "SYS" {
		t.Fatalf("system prompt harus tetap di awal: %+v", out[0])
	}
	if !strings.Contains(out[1].Content, "pesan lama satu") {
		t.Fatalf("ringkasan harus memuat pesan lama: %q", out[1].Content)
	}
	last := out[len(out)-1]
	if last.Content != "pesan terakhir 2" {
		t.Fatalf("pesan terakhir harus dipertahankan: %+v", last)
	}
	if len(out) >= len(msgs) {
		t.Fatalf("harus lebih pendek: %d vs %d", len(out), len(msgs))
	}
	// pesan tool tidak boleh menjadi pesan pertama setelah system (dipotong di tengah tool call)
	if out[1].Role == "tool" {
		t.Fatal("tidak boleh mulai dengan pesan tool")
	}
	// pastikan pemotongan tidak memutus rangkaian assistant(tool_calls) → tool
	for i := 2; i < len(out); i++ {
		if out[i].Role == "tool" {
			found := false
			for j := i - 1; j >= 0; j-- {
				if out[j].Role == "assistant" && len(out[j].ToolCalls) > 0 {
					found = true
					break
				}
				if out[j].Role == "user" {
					break
				}
			}
			if !found {
				t.Fatalf("pesan tool yatim di index %d", i)
			}
		}
	}
}

func TestCompactNoOpWhenShort(t *testing.T) {
	msgs := []Message{{Role: "user", Content: "a"}, {Role: "assistant", Content: "b"}}
	if _, ok := compactMessages(msgs, 8); ok {
		t.Fatal("tidak boleh meringkas percakapan pendek")
	}
}

func TestMaybeCompactThreshold(t *testing.T) {
	cfg := defaultConfig()
	cfg.ContextLimit = 100 // batas kecil untuk uji
	small := []Message{{Role: "user", Content: "halo"}}
	if maybeCompact(&small, cfg) {
		t.Fatal("kecil tidak boleh diringkas")
	}
	var big []Message
	big = append(big, Message{Role: "system", Content: "s"})
	for i := 0; i < 60; i++ {
		big = append(big, Message{Role: "user", Content: strings.Repeat("x", 200)})
		big = append(big, Message{Role: "assistant", Content: strings.Repeat("y", 200)})
	}
	if !maybeCompact(&big, cfg) {
		t.Fatal("besar harus diringkas")
	}
	if big[0].Role != "system" {
		t.Fatal("system hilang")
	}
}

// ---- handler web baru ----

func newTestWeb(t *testing.T) (*webServer, http.Handler) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	cfg := defaultConfig()
	cfg.APIKey = "sk-test"
	s := &webServer{cfg: cfg, token: "tok_test_1234567890", allowedHosts: map[string]bool{"127.0.0.1:8717": true}, pending: map[string]*pendingApproval{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/abort", s.handleAbort)
	mux.HandleFunc("/api/sessions/delete", s.handleSessionDelete)
	mux.HandleFunc("/api/sessions/rename", s.handleSessionRename)
	mux.HandleFunc("/api/sessions/export", s.handleSessionExport)
	mux.HandleFunc("/api/sessions", s.handleSessions)
	return s, s.securityMiddleware(mux)
}

func reqWeb(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, path, nil)
	} else {
		r = httptest.NewRequest(method, path, bytes.NewBufferString(body))
		r.Header.Set("Content-Type", "application/json")
	}
	r.Host = "127.0.0.1:8717"
	r.Header.Set("X-Cfcode-Token", "tok_test_1234567890")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func writeTestSession(t *testing.T, name string, msgs []Message) {
	t.Helper()
	dir, err := sessionDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(msgs)
	if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestWebAbortWhenIdle(t *testing.T) {
	_, h := newTestWeb(t)
	w := reqWeb(h, "POST", "/api/abort", "{}")
	if w.Code != 200 {
		t.Fatalf("code=%d body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"running":false`) {
		t.Fatalf("body=%s", w.Body.String())
	}
	if w2 := reqWeb(h, "GET", "/api/abort", ""); w2.Code != 405 {
		t.Fatalf("GET harus 405, dapat %d", w2.Code)
	}
}

func TestWebSessionRenameExportDelete(t *testing.T) {
	_, h := newTestWeb(t)
	name := "session-20261222-000000-abc123.json"
	writeTestSession(t, name, []Message{
		{Role: "system", Content: "SYS"},
		{Role: "user", Content: "halo judul asli"},
		{Role: "assistant", Content: "jawaban **tebal**"},
	})

	// list awal (memanaskan cache daftar sesi)
	warm := reqWeb(h, "GET", "/api/sessions", "")
	if warm.Code != 200 || !strings.Contains(warm.Body.String(), "halo judul asli") {
		t.Fatalf("list awal code=%d body=%s", warm.Code, warm.Body.String())
	}

	// rename
	w := reqWeb(h, "POST", "/api/sessions/rename", fmt.Sprintf(`{"name":%q,"title":"Judul Baru"}`, name))
	if w.Code != 200 {
		t.Fatalf("rename code=%d body=%s", w.Code, w.Body.String())
	}
	w = reqWeb(h, "GET", "/api/sessions", "")
	var list struct {
		Sessions []struct {
			Name  string `json:"name"`
			Title string `json:"title"`
		} `json:"sessions"`
	}
	json.Unmarshal(w.Body.Bytes(), &list)
	if len(list.Sessions) != 1 || list.Sessions[0].Title != "Judul Baru" {
		t.Fatalf("judul tidak berubah: %+v", list.Sessions)
	}

	// export
	w = reqWeb(h, "GET", "/api/sessions/export?name="+name, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "## User") || !strings.Contains(w.Body.String(), "jawaban **tebal**") {
		t.Fatalf("export code=%d body=%s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/markdown") {
		t.Fatalf("content-type export=%q", ct)
	}

	// invalid name
	w = reqWeb(h, "GET", "/api/sessions/export?name=../secret.json", "")
	if w.Code != 400 {
		t.Fatalf("nama tidak valid harus 400, dapat %d", w.Code)
	}

	// delete
	w = reqWeb(h, "POST", "/api/sessions/delete", fmt.Sprintf(`{"name":%q}`, name))
	if w.Code != 200 {
		t.Fatalf("delete code=%d body=%s", w.Code, w.Body.String())
	}
	w = reqWeb(h, "GET", "/api/sessions", "")
	if strings.Contains(w.Body.String(), name) {
		t.Fatalf("sesi masih ada setelah dihapus: %s", w.Body.String())
	}
	// delete lagi -> 404
	w = reqWeb(h, "POST", "/api/sessions/delete", fmt.Sprintf(`{"name":%q}`, name))
	if w.Code != 404 {
		t.Fatalf("delete kedua harus 404, dapat %d", w.Code)
	}
	// judul kustom ikut terhapus dari .titles.json
	if titles := loadSessionTitles(); titles != nil {
		if _, ok := titles[name]; ok {
			t.Fatalf("entri judul masih tersisa setelah delete: %v", titles)
		}
	}
}

func TestWebAbortCancelsRunning(t *testing.T) {
	s, h := newTestWeb(t)
	ctx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	s.busy = true
	s.abort = cancel
	s.mu.Unlock()
	w := reqWeb(h, "POST", "/api/abort", "{}")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"running":true`) {
		t.Fatalf("abort code=%d body=%s", w.Code, w.Body.String())
	}
	select {
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("cancel tidak dipanggil")
	}
}
