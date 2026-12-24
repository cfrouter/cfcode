package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// Subs (hasil fan-out) tidak boleh ikut dikirim ke upstream.
func TestChatStreamOmitsSubsFromUpstream(t *testing.T) {
	var gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	msgs := []Message{
		{Role: "user", Content: "halo"},
		{Role: "assistant", Content: externalAnswerMarker + "\n## pi\nhasil pi\n", Subs: []SubResult{{Name: "pi", Text: "hasil pi", Chars: 8}}},
	}
	if _, err := chatStream(context.Background(), testCfg(srv.URL), msgs, nil, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(gotBody, "\"subs\"") || strings.Contains(gotBody, "\"chars\"") {
		t.Fatalf("subs ikut terkirim ke upstream: %s", gotBody)
	}
	// Bandingkan dengan bentuk Message langsung: kunci per pesan hanya role/content/tool*.
	var sent struct {
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal([]byte(gotBody), &sent); err != nil {
		t.Fatal(err)
	}
	for _, m := range sent.Messages {
		if _, ok := m["subs"]; ok {
			t.Fatalf("pesan memuat kunci subs: %v", m)
		}
	}
	if !strings.Contains(gotBody, "hasil backend eksternal") {
		t.Fatalf("content asli hilang dari upstream: %s", gotBody)
	}
}

// SubResults tersimpan di sesi, dikembalikan oleh /api/sessions/load, dan export
// menulis blok per backend tanpa penanda mentah.
func TestFanOutSessionLoadExport(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s := &webServer{cfg: defaultConfig(), token: "tok_test_1234567890", allowedHosts: map[string]bool{"127.0.0.1:8717": true}, pending: map[string]*pendingApproval{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/sessions/load", s.handleSessionLoad)
	mux.HandleFunc("/api/sessions/export", s.handleSessionExport)
	h := s.securityMiddleware(mux)

	name := "session-20261223-000000-fanout.json"
	subs := []SubResult{
		{Name: "pi", Text: "baris satu\nbaris dua", Chars: 22},
		{Name: "pi2", Text: "", Error: "dibatalkan", Chars: 0},
	}
	writeTestSession(t, name, []Message{
		{Role: "user", Content: "halo fanout"},
		{Role: "assistant", Content: externalAnswerMarker + "\n## pi\nbaris satu\nbaris dua\n", Subs: subs},
	})

	w := reqWeb(h, "POST", "/api/sessions/load", fmt.Sprintf(`{"name":%q}`, name))
	if w.Code != 200 {
		t.Fatalf("load code=%d body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		Messages []struct {
			Role string      `json:"role"`
			Text string      `json:"text"`
			Subs []SubResult `json:"subs"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Messages) != 2 || len(resp.Messages[1].Subs) != 2 {
		t.Fatalf("subs tidak dikembalikan: %s", w.Body.String())
	}
	if resp.Messages[1].Subs[0].Name != "pi" || resp.Messages[1].Subs[0].Text != "baris satu\nbaris dua" {
		t.Fatalf("subs[0] salah: %+v", resp.Messages[1].Subs[0])
	}
	if resp.Messages[1].Subs[1].Error != "dibatalkan" {
		t.Fatalf("subs[1] salah: %+v", resp.Messages[1].Subs[1])
	}

	w = reqWeb(h, "GET", "/api/sessions/export?name="+name, "")
	if w.Code != 200 {
		t.Fatalf("export code=%d body=%s", w.Code, w.Body.String())
	}
	ex := w.Body.String()
	if strings.Contains(ex, "[hasil backend eksternal]") || strings.Contains(ex, "## cfcode") {
		t.Fatalf("export masih memuat penanda mentah: %s", ex)
	}
	if !strings.Contains(ex, "## pi\n\nbaris satu\nbaris dua") || !strings.Contains(ex, "## pi2") || !strings.Contains(ex, "_gagal: dibatalkan_") {
		t.Fatalf("export per backend tidak lengkap: %s", ex)
	}

	// Sesi lama tanpa Subs tetap diekspor.
	old := "session-20261223-000001-lama.json"
	writeTestSession(t, old, []Message{
		{Role: "user", Content: "lama"},
		{Role: "assistant", Content: "jawaban lama"},
	})
	w = reqWeb(h, "GET", "/api/sessions/export?name="+old, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "## cfcode\n\njawaban lama") {
		t.Fatalf("export lama code=%d body=%s", w.Code, w.Body.String())
	}
}

// fanOut mengembalikan hasil per backend berurutan sesuai daftar backends
// (termasuk error), tanpa kehilangan output.
func TestFanOutResultsOrdered(t *testing.T) {
	if testing.Short() {
		t.Skip("menjalankan proses shell")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "pi")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho halo dari pi\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", t.TempDir())
	var eventsMu sync.Mutex
	var events []string
	res := fanOut(context.Background(), defaultConfig(), []string{"pi", "tidak-ada"}, "hai", func(kind string, data map[string]any) {
		eventsMu.Lock()
		events = append(events, kind)
		eventsMu.Unlock()
	})
	if len(res) != 2 {
		t.Fatalf("hasil=%d want 2: %+v", len(res), res)
	}
	if res[0].Name != "pi" || strings.TrimSpace(res[0].Text) != "halo dari pi" || res[0].Error != "" {
		t.Fatalf("res[0]=%+v", res[0])
	}
	if res[1].Name != "tidak-ada" || res[1].Error == "" {
		t.Fatalf("res[1]=%+v", res[1])
	}
	joined := strings.Join(events, ",")
	if !strings.Contains(joined, "sub_start") || !strings.Contains(joined, "sub_end") || !strings.HasSuffix(joined, "done") {
		t.Fatalf("event=%s", joined)
	}
}
