package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// pngMinimal = PNG 1x1 valid (magic bytes benar).
var pngMinimal = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x02\x00\x00\x00\x90wS\xde\x00\x00\x00\x0cIDATx\x9cc\xf8\xcf\xc0\x00\x00\x03\x01\x01\x00\x18\xdd\x8d\xb0\x00\x00\x00\x00IEND\xaeB`\x82")

func TestUploadAndUploadFile(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s := newWebServer(defaultConfig(), []string{"127.0.0.1:8717"})

	// bukan gambar → 400
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/upload", strings.NewReader(`{"name":"a.txt","data_base64":"`+base64.StdEncoding.EncodeToString([]byte("halo"))+`"}`))
	req.Header.Set("Content-Type", "application/json")
	s.handleUpload(rec, req)
	if rec.Code != 400 {
		t.Fatalf("upload non-gambar harus 400, dapat %d: %s", rec.Code, rec.Body.String())
	}

	// gambar valid → 200 dan file tersimpan
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/upload", strings.NewReader(`{"name":"foto.png","data_base64":"`+base64.StdEncoding.EncodeToString(pngMinimal)+`"}`))
	req.Header.Set("Content-Type", "application/json")
	s.handleUpload(rec, req)
	if rec.Code != 200 {
		t.Fatalf("upload png gagal %d: %s", rec.Code, rec.Body.String())
	}
	var up struct {
		Path string `json:"path"`
		Name string `json:"name"`
		Mime string `json:"mime"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &up); err != nil {
		t.Fatal(err)
	}
	if up.Path == "" || up.Mime != "image/png" || up.Name != "foto.png" {
		t.Fatalf("hasil upload salah: %+v", up)
	}
	dir, _ := uploadsDir()
	if _, err := os.Stat(filepath.Join(dir, up.Path)); err != nil {
		t.Fatalf("file upload tidak ada di disk: %v", err)
	}

	// GET file → isi sama + content-type gambar
	rec = httptest.NewRecorder()
	s.handleUploadFile(rec, httptest.NewRequest(http.MethodGet, "/api/upload/file?path="+up.Path, nil))
	if rec.Code != 200 || !bytes.Equal(rec.Body.Bytes(), pngMinimal) {
		t.Fatalf("upload file get salah: %d len=%d", rec.Code, rec.Body.Len())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/png" {
		t.Fatalf("content-type = %q", ct)
	}

	// path traversal ditolak
	rec = httptest.NewRecorder()
	s.handleUploadFile(rec, httptest.NewRequest(http.MethodGet, "/api/upload/file?path=../config.json", nil))
	if rec.Code != 400 {
		t.Fatalf("traversal harus 400, dapat %d", rec.Code)
	}

	// GET /api/upload → 405
	rec = httptest.NewRecorder()
	s.handleUpload(rec, httptest.NewRequest(http.MethodGet, "/api/upload", nil))
	if rec.Code != 405 {
		t.Fatalf("GET /api/upload harus 405, dapat %d", rec.Code)
	}

	// imageParts membaca file sebagai data URL
	parts := imageParts([]Upload{{Path: up.Path}})
	if len(parts) != 1 {
		t.Fatalf("imageParts = %+v", parts)
	}
	iu := parts[0]["image_url"].(map[string]any)
	if !strings.HasPrefix(iu["url"].(string), "data:image/png;base64,") {
		t.Fatalf("data url salah: %v", iu["url"])
	}
}

func TestToChatMessagesWithImages(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir, _ := uploadsDir()
	_ = os.MkdirAll(dir, 0o700)
	name := "abcdef0123456789abcd.png"
	if err := os.WriteFile(filepath.Join(dir, name), pngMinimal, 0o600); err != nil {
		t.Fatal(err)
	}
	msgs := []Message{
		{Role: "user", Content: "apa ini?", Images: []Upload{{Path: name, Name: "foto.png"}}},
		{Role: "assistant", Content: "gambar"},
	}
	cm := toChatMessages(msgs)
	if len(cm) != 2 {
		t.Fatalf("len = %d", len(cm))
	}
	arr, ok := cm[0].Content.([]map[string]any)
	if !ok || len(arr) != 2 {
		t.Fatalf("content harus array 2 bagian, dapat %#v", cm[0].Content)
	}
	if arr[0]["type"] != "text" || arr[0]["text"] != "apa ini?" {
		t.Fatalf("bagian text salah: %#v", arr[0])
	}
	if arr[1]["type"] != "image_url" {
		t.Fatalf("bagian gambar salah: %#v", arr[1])
	}
	if s, ok := cm[1].Content.(string); !ok || s != "gambar" {
		t.Fatalf("pesan tanpa gambar harus string biasa: %#v", cm[1].Content)
	}
	// tanpa gambar → string biasa
	plain := toChatMessages([]Message{{Role: "user", Content: "halo"}})
	if s, ok := plain[0].Content.(string); !ok || s != "halo" {
		t.Fatalf("content biasa berubah: %#v", plain[0].Content)
	}
	// includeImages=false → string biasa
	noImg := toChatMessagesWith(msgs, false)
	if s, ok := noImg[0].Content.(string); !ok || s != "apa ini?" {
		t.Fatalf("includeImages=false harus string: %#v", noImg[0].Content)
	}
}

// Upstream menolak content multi-part (400) → chatStream ulang tanpa gambar.
func TestChatStreamFallsBackWhenImagesRejected(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir, _ := uploadsDir()
	_ = os.MkdirAll(dir, 0o700)
	name := "abcdef0123456789abcd.png"
	if err := os.WriteFile(filepath.Join(dir, name), pngMinimal, 0o600); err != nil {
		t.Fatal(err)
	}
	var calls int32
	var secondBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		b, _ := io.ReadAll(r.Body)
		if n == 1 {
			w.WriteHeader(400)
			fmt.Fprint(w, `{"error":"content must be string"}`)
			return
		}
		secondBody = string(b)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	msgs := []Message{{Role: "user", Content: "lihat", Images: []Upload{{Path: name}}}}
	res, err := chatStream(context.Background(), testCfg(srv.URL), msgs, nil, nil)
	if err != nil {
		t.Fatalf("chatStream harus berhasil setelah fallback: %v", err)
	}
	if !res.ImagesDropped {
		t.Fatal("res.ImagesDropped harus true")
	}
	if calls != 2 {
		t.Fatalf("harus 2 request (dengan lalu tanpa gambar), dapat %d", calls)
	}
	if strings.Contains(secondBody, "image_url") {
		t.Fatalf("request kedua masih memuat gambar: %s", secondBody)
	}
}

// Subagent: tool memanggil agent cfcode kedua dengan konteks terisolasi.
func TestSubagentToolRunsIsolatedAgent(t *testing.T) {
	ws := withWorkspace(t)
	t.Setenv("HOME", t.TempDir())
	var prompts []string
	var calls int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var body struct {
			Messages []Message `json:"messages"`
		}
		_ = json.Unmarshal(b, &body)
		var last string
		for _, m := range body.Messages {
			if m.Role == "user" {
				last = m.Content
			}
		}
		prompts = append(prompts, last)
		n := atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			// induk memanggil tool subagent
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c1\",\"type\":\"function\",\"function\":{\"name\":\"subagent\",\"arguments\":\"{\\\"type\\\":\\\"scout\\\",\\\"prompt\\\":\\\"periksa a.txt\\\"}\"}}]}}]}\n\n")
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n")
		} else if n == 2 {
			// subagent menjawab
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"HASIL-SCOUT\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		} else {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"FINAL-INDUK\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		}
	}))
	defer up.Close()
	_ = os.WriteFile(filepath.Join(ws, "a.txt"), []byte("isi"), 0o644)
	cfg := testCfg(up.URL)
	msgs := []Message{{Role: "user", Content: "tolong cek repo"}}
	var events []string
	_, stats, err := runAgent(context.Background(), cfg, &msgs, func(string, map[string]any) (bool, string) { return true, "" }, func(kind string, data map[string]any) {
		events = append(events, kind)
	})
	if err != nil {
		t.Fatalf("runAgent error: %v", err)
	}
	if stats.Turns != 2 {
		t.Fatalf("induk harus 2 turn (panggil subagent + jawaban akhir), dapat %d", stats.Turns)
	}
	if !strings.Contains(strings.Join(func() []string {
		var out []string
		for _, m := range msgs {
			out = append(out, m.Content)
		}
		return out
	}(), "|"), "FINAL-INDUK") {
		t.Fatalf("jawaban akhir induk tidak ada di riwayat: %+v", msgs)
	}
	found := false
	for _, p := range prompts {
		if p == "periksa a.txt" {
			found = true
		}
	}
	if !found {
		t.Fatalf("subagent tidak menerima prompt terisolasi: %v", prompts)
	}
	joined := strings.Join(events, ",")
	if !strings.Contains(joined, "sub_start") || !strings.Contains(joined, "sub_end") {
		t.Fatalf("event subagent tidak dikirim: %s", joined)
	}
	// jawaban subagent masuk sebagai hasil tool di riwayat induk
	hasToolResult := false
	for _, m := range msgs {
		if m.Role == "tool" && m.Name == "subagent" && strings.Contains(m.Content, "HASIL-SCOUT") {
			hasToolResult = true
		}
	}
	if !hasToolResult {
		t.Fatal("hasil subagent tidak masuk sebagai tool result di riwayat induk")
	}
}

// Subagent read-only tidak boleh menulis file walau approver mengizinkan.
func TestSubagentReadOnlyBlocksWrites(t *testing.T) {
	ws := withWorkspace(t)
	t.Setenv("HOME", t.TempDir())
	var calls int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"s1\",\"type\":\"function\",\"function\":{\"name\":\"subagent\",\"arguments\":\"{\\\"type\\\":\\\"reviewer\\\",\\\"prompt\\\":\\\"tulis file\\\"}\"}}]}}]}\n\n")
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n")
		} else if n == 2 {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"w1\",\"type\":\"function\",\"function\":{\"name\":\"write_file\",\"arguments\":\"{\\\"path\\\":\\\"jahat.txt\\\",\\\"content\\\":\\\"x\\\"}\"}}]}}]}\n\n")
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n")
		} else {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"selesai\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		}
	}))
	defer up.Close()
	msgs := []Message{{Role: "user", Content: "go"}}
	_, _, err := runAgent(context.Background(), testCfg(up.URL), &msgs, func(string, map[string]any) (bool, string) { return true, "" }, nil)
	if err != nil {
		t.Fatalf("runAgent error: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ws, "jahat.txt")); err == nil {
		t.Fatal("BUG: subagent read-only berhasil menulis file")
	}
}

func TestUltracodeEndpointAndPrompt(t *testing.T) {
	defer setUltracodeMode(false)
	ws := withWorkspace(t)
	s := newWebServer(defaultConfig(), []string{"127.0.0.1:8717"})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/ultracode", strings.NewReader(`{"enabled":true}`))
	req.Header.Set("Content-Type", "application/json")
	s.handleUltracode(rec, req)
	if rec.Code != 200 || !ultracodeEnabled() {
		t.Fatalf("ultracode tidak aktif: %d %s", rec.Code, rec.Body.String())
	}
	if p := systemPrompt(defaultConfig(), ws); !strings.Contains(p, "ULTRACODE AKTIF") {
		t.Fatalf("systemPrompt tanpa blok Ultracode: %q", p[:120])
	}
	setUltracodeMode(false)
	if p := systemPrompt(defaultConfig(), ws); strings.Contains(p, "ULTRACODE AKTIF") {
		t.Fatal("blok Ultracode masih ada setelah dimatikan")
	}
	rec = httptest.NewRecorder()
	s.handleUltracode(rec, httptest.NewRequest(http.MethodDelete, "/api/ultracode", nil))
	if rec.Code != 405 {
		t.Fatalf("DELETE harus 405, dapat %d", rec.Code)
	}
}

// Checkpoint: turn membuat checkpoint berisi riwayat sebelum pesan user;
// restore mengembalikan percakapan dan (opsional) isi file.
func TestCheckpointCreatedAndRestored(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ws := t.TempDir()
	oldWd, _ := os.Getwd()
	if err := os.Chdir(ws); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(oldWd)
	_ = os.WriteFile(filepath.Join(ws, "f.txt"), []byte("asli\n"), 0o644)

	var calls int32
	writeContent := "baru1\n"
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "text/event-stream")
		if n%2 == 1 {
			argsObj, _ := json.Marshal(map[string]any{"path": "f.txt", "content": writeContent})
			tc := fmt.Sprintf(`{"index":0,"id":"c%d","type":"function","function":{"name":"write_file","arguments":%s}}`, n, mustJSONString(string(argsObj)))
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[%s]}}]}\n\n", tc)
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n")
		} else {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"selesai\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		}
	}))
	defer up.Close()
	cfg := testCfg(up.URL)
	cfg.AutoApprove = true
	cfg.MaxTurns = 5
	s := &webServer{cfg: cfg, token: "tok_test_1234567890", allowedHosts: map[string]bool{"127.0.0.1:8717": true}, pending: map[string]*pendingApproval{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/chat", s.handleChat)
	mux.HandleFunc("/api/checkpoints", s.handleCheckpoints)
	mux.HandleFunc("/api/checkpoints/restore", s.handleCheckpointRestore)
	h := s.securityMiddleware(mux)

	if w := reqWeb(h, "POST", "/api/chat", `{"text":"ubah f.txt"}`); w.Code != 200 {
		t.Fatalf("chat gagal %d: %s", w.Code, w.Body.String())
	}
	// file sudah berubah
	b, _ := os.ReadFile(filepath.Join(ws, "f.txt"))
	if string(b) != "baru1\n" {
		t.Fatalf("file tidak berubah: %q", b)
	}
	// checkpoint tersimpan untuk sesi
	w := reqWeb(h, "GET", "/api/checkpoints", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "f.txt") || !strings.Contains(w.Body.String(), "ubah f.txt") {
		t.Fatalf("checkpoints salah: %d %s", w.Code, w.Body.String())
	}
	// restore tanpa file → percakapan kembali kosong, file tetap baru
	w = reqWeb(h, "POST", "/api/checkpoints/restore", `{"restore_files":false}`)
	if w.Code != 200 {
		t.Fatalf("restore gagal %d: %s", w.Code, w.Body.String())
	}
	b, _ = os.ReadFile(filepath.Join(ws, "f.txt"))
	if string(b) != "baru1\n" {
		t.Fatalf("restore_files=false tidak boleh mengubah file: %q", b)
	}
	s.mu.Lock()
	n := len(s.msgs)
	s.mu.Unlock()
	if n != 0 {
		t.Fatalf("riwayat harus kembali ke sebelum pesan user (0), dapat %d", n)
	}
	// Dua turn berturut-turut: file ditulis "baru1" lalu "baru2".
	writeContent = "baru1\n"
	if w := reqWeb(h, "POST", "/api/chat", `{"text":"ubah 1"}`); w.Code != 200 {
		t.Fatalf("chat kedua gagal %d: %s", w.Code, w.Body.String())
	}
	writeContent = "baru2\n"
	if w := reqWeb(h, "POST", "/api/chat", `{"text":"ubah 2"}`); w.Code != 200 {
		t.Fatalf("chat ketiga gagal %d: %s", w.Code, w.Body.String())
	}
	if b, _ := os.ReadFile(filepath.Join(ws, "f.txt")); string(b) != "baru2\n" {
		t.Fatalf("file harus baru2, dapat %q", b)
	}
	// restore checkpoint terbaru IKUT file → isi kembali ke sebelum turn "ubah 2" = baru1
	w = reqWeb(h, "POST", "/api/checkpoints/restore", `{"restore_files":true}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"files":["f.txt"]`) {
		t.Fatalf("restore file gagal: %d %s", w.Code, w.Body.String())
	}
	if b, _ := os.ReadFile(filepath.Join(ws, "f.txt")); string(b) != "baru1\n" {
		t.Fatalf("file tidak dipulihkan ke baru1: %q", b)
	}
	// checkpoint tersisa 1 (dari turn "ubah 1"; sebelum turn itu file sudah baru1)
	w = reqWeb(h, "POST", "/api/checkpoints/restore", `{"restore_files":true}`)
	if w.Code != 200 {
		t.Fatalf("restore terakhir gagal: %d %s", w.Code, w.Body.String())
	}
	if b, _ := os.ReadFile(filepath.Join(ws, "f.txt")); string(b) != "baru1\n" {
		t.Fatalf("file harus sesuai snapshot sebelum 'ubah 1' (baru1): %q", b)
	}
	s.mu.Lock()
	n = len(s.msgs)
	s.mu.Unlock()
	if n != 0 {
		t.Fatalf("riwayat harus kosong setelah restore ke checkpoint pertama, dapat %d", n)
	}
	// restore saat tidak ada checkpoint → 404
	w = reqWeb(h, "POST", "/api/checkpoints/restore", `{"restore_files":true}`)
	if w.Code != 404 {
		t.Fatalf("restore kosong harus 404, dapat %d", w.Code)
	}
}

func mustJSONString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
