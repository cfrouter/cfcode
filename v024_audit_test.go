package main

import (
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
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Turn yang menulis file yang sama dua kali harus bisa di-undo ke isi sebelum
// turn (snapshot PERTAMA), bukan ke isi tulisan pertama.
func TestCheckpointDedupeRepeatedWrites(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ws := withWorkspace(t)
	if err := os.WriteFile(filepath.Join(ws, "f.txt"), []byte("asli\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var calls int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "text/event-stream")
		switch n {
		case 1, 2:
			content := "satu\n"
			if n == 2 {
				content = "dua\n"
			}
			argsObj, _ := json.Marshal(map[string]any{"path": "f.txt", "content": content})
			tc := fmt.Sprintf(`{"index":0,"id":"c%d","type":"function","function":{"name":"write_file","arguments":%s}}`, n, mustJSONString(string(argsObj)))
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[%s]}}]}\n\n", tc)
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n")
		default:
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

	if w := reqWeb(h, "POST", "/api/chat", `{"text":"tulis dua kali"}`); w.Code != 200 {
		t.Fatalf("chat gagal %d: %s", w.Code, w.Body.String())
	}
	if b, _ := os.ReadFile(filepath.Join(ws, "f.txt")); string(b) != "dua\n" {
		t.Fatalf("file harus dua, dapat %q", b)
	}
	w := reqWeb(h, "GET", "/api/checkpoints", "")
	if strings.Contains(w.Body.String(), `["f.txt","f.txt"]`) {
		t.Fatalf("checkpoint duplikat file: %s", w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"files":["f.txt"]`) {
		t.Fatalf("checkpoint harus 1 file: %s", w.Body.String())
	}
	w = reqWeb(h, "POST", "/api/checkpoints/restore", `{"restore_files":true}`)
	if w.Code != 200 {
		t.Fatalf("restore gagal %d: %s", w.Code, w.Body.String())
	}
	if b, _ := os.ReadFile(filepath.Join(ws, "f.txt")); string(b) != "asli\n" {
		t.Fatalf("file harus kembali ke isi sebelum turn (asli), dapat %q", b)
	}
}

// Perubahan file oleh subagent worker harus ikut tercatat di checkpoint induk.
func TestSubagentWorkerFileRecordedInCheckpoint(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ws := withWorkspace(t)
	if err := os.WriteFile(filepath.Join(ws, "x.txt"), []byte("asli-x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var calls int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "text/event-stream")
		switch n {
		case 1: // induk minta worker
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"s1\",\"type\":\"function\",\"function\":{\"name\":\"subagent\",\"arguments\":\"{\\\"type\\\":\\\"worker\\\",\\\"prompt\\\":\\\"TUGAS-W\\\"}\"}}]}}]}\n\n")
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n")
		case 2: // worker menulis file
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"w1\",\"type\":\"function\",\"function\":{\"name\":\"write_file\",\"arguments\":\"{\\\"path\\\":\\\"x.txt\\\",\\\"content\\\":\\\"sub\\\"}\"}}]}}]}\n\n")
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n")
		case 3:
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"SELESAI-W\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		default:
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"FINAL\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		}
	}))
	defer up.Close()
	msgs := []Message{{Role: "user", Content: "go"}}
	_, stats, err := runAgent(context.Background(), testCfg(up.URL), &msgs, func(string, map[string]any) (bool, string) { return true, "" }, nil)
	if err != nil {
		t.Fatalf("runAgent error: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(ws, "x.txt")); string(b) != "sub" {
		t.Fatalf("worker tidak menulis file: %q", b)
	}
	found := false
	for _, sn := range stats.ChangedFiles {
		if filepath.Base(sn.path) == "x.txt" {
			found = true
			if string(sn.before) != "asli-x\n" {
				t.Fatalf("snapshot before salah: %q", sn.before)
			}
		}
	}
	if !found {
		t.Fatalf("perubahan file subagent tidak tercatat di ChangedFiles induk: %+v", stats.ChangedFiles)
	}
	cpf := checkpointFilesFromSnaps(stats.ChangedFiles)
	if len(cpf) != 1 || cpf[0].Path != "x.txt" {
		t.Fatalf("checkpoint files salah: %+v", cpf)
	}
	if dec, _ := base64.StdEncoding.DecodeString(cpf[0].Before); string(dec) != "asli-x\n" {
		t.Fatalf("before checkpoint salah: %q", dec)
	}
}

// 413 payload too large (mis. batas body gateway) juga harus fallback tanpa gambar.
func TestChatStreamFallsBackWhenPayloadTooLarge(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir, _ := uploadsDir()
	_ = os.MkdirAll(dir, 0o700)
	name := "abcdef0123456789abcd.png"
	if err := os.WriteFile(filepath.Join(dir, name), pngMinimal, 0o600); err != nil {
		t.Fatal(err)
	}
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		b, _ := io.ReadAll(r.Body)
		if n == 1 {
			w.WriteHeader(413)
			fmt.Fprint(w, `{"error":"payload too large"}`)
			return
		}
		if strings.Contains(string(b), "image_url") {
			t.Errorf("request kedua masih memuat gambar")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	msgs := []Message{{Role: "user", Content: "lihat", Images: []Upload{{Path: name}}}}
	res, err := chatStream(context.Background(), testCfg(srv.URL), msgs, nil, nil)
	if err != nil {
		t.Fatalf("chatStream harus berhasil setelah fallback 413: %v", err)
	}
	if !res.ImagesDropped || calls != 2 {
		t.Fatalf("fallback 413 salah: dropped=%v calls=%d", res.ImagesDropped, calls)
	}
}

// Pesan berisi gambar saja (tanpa teks) harus diterima.
func TestHandleChatAllowsImageOnlyMessage(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	withWorkspace(t)
	dir, _ := uploadsDir()
	_ = os.MkdirAll(dir, 0o700)
	name := "abcdef0123456789abcd.png"
	if err := os.WriteFile(filepath.Join(dir, name), pngMinimal, 0o600); err != nil {
		t.Fatal(err)
	}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"gambar kucing\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer up.Close()
	cfg := testCfg(up.URL)
	cfg.AutoApprove = true
	cfg.MaxTurns = 3
	s := &webServer{cfg: cfg, token: "tok_test_1234567890", allowedHosts: map[string]bool{"127.0.0.1:8717": true}, pending: map[string]*pendingApproval{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/chat", s.handleChat)
	h := s.securityMiddleware(mux)
	w := reqWeb(h, "POST", "/api/chat", `{"text":"","images":[{"path":"`+name+`","name":"foto.png"}]}`)
	if w.Code != 200 {
		t.Fatalf("chat gambar-saja harus 200, dapat %d: %s", w.Code, w.Body.String())
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var user *Message
	for i := range s.msgs {
		if s.msgs[i].Role == "user" {
			user = &s.msgs[i]
		}
	}
	if user == nil || len(user.Images) != 1 || strings.TrimSpace(user.Content) == "" {
		t.Fatalf("pesan user gambar-saja salah: %+v", user)
	}
}

// Dua panggilan subagent dalam satu jawaban harus berjalan paralel (bukan
// berurutan) dan punya blok/back-end unik.
func TestSubagentParallelInOneMessage(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	withWorkspace(t)
	var inflight, maxIn int32
	bump := func() {
		n := atomic.AddInt32(&inflight, 1)
		for {
			m := atomic.LoadInt32(&maxIn)
			if n <= m || atomic.CompareAndSwapInt32(&maxIn, m, n) {
				break
			}
		}
	}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var body struct {
			Messages []Message `json:"messages"`
		}
		_ = json.Unmarshal(b, &body)
		var lastUser string
		sawTool := false
		for _, m := range body.Messages {
			if m.Role == "user" {
				lastUser = m.Content
			}
			if m.Role == "tool" {
				sawTool = true
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		switch {
		case lastUser == "TUGAS-A" || lastUser == "TUGAS-B":
			bump()
			time.Sleep(300 * time.Millisecond)
			atomic.AddInt32(&inflight, -1)
			hasil := "HASIL-A"
			if lastUser == "TUGAS-B" {
				hasil = "HASIL-B"
			}
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", hasil)
		case sawTool:
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"SELESAI\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		default:
			a1 := mustJSONString(`{"type":"scout","prompt":"TUGAS-A"}`)
			a2 := mustJSONString(`{"type":"scout","prompt":"TUGAS-B"}`)
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c1\",\"type\":\"function\",\"function\":{\"name\":\"subagent\",\"arguments\":%s}},{\"index\":1,\"id\":\"c2\",\"type\":\"function\",\"function\":{\"name\":\"subagent\",\"arguments\":%s}}]}}]}\n\n", a1, a2)
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n")
		}
	}))
	defer up.Close()
	msgs := []Message{{Role: "user", Content: "kerjakan dua hal"}}
	var mu sync.Mutex
	var labels []string
	_, stats, err := runAgent(context.Background(), testCfg(up.URL), &msgs, func(string, map[string]any) (bool, string) { return true, "" }, func(kind string, data map[string]any) {
		if kind != "sub_start" {
			return
		}
		mu.Lock()
		labels = append(labels, fmt.Sprint(data["backend"]))
		mu.Unlock()
	})
	if err != nil {
		t.Fatalf("runAgent error: %v", err)
	}
	if stats.Turns != 2 {
		t.Fatalf("induk harus 2 turn, dapat %d", stats.Turns)
	}
	if maxIn < 2 {
		t.Fatalf("subagent tidak paralel: maksimum bersamaan = %d", maxIn)
	}
	joined := strings.Join(func() []string {
		var out []string
		for _, m := range msgs {
			if m.Role == "tool" {
				out = append(out, m.Content)
			}
		}
		return out
	}(), "|")
	if !strings.Contains(joined, "HASIL-A") || !strings.Contains(joined, "HASIL-B") {
		t.Fatalf("hasil kedua subagent tidak ada: %q", joined)
	}
	mu.Lock()
	defer mu.Unlock()
	all := strings.Join(labels, ",")
	if !strings.Contains(all, "subagent:scout") || !strings.Contains(all, "subagent:scout#2") {
		t.Fatalf("label subagent paralel harus unik: %q", all)
	}
}
