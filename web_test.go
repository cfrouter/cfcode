package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Automation task dengan allow_mutations=false tidak boleh mewarisi auto_approve
// global: approval closure harus tetap menolak tool mutating.
func TestAutomationAllowMutationsFalseIgnoresGlobalAutoApprove(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("butuh shell")
	}
	t.Setenv("HOME", t.TempDir())
	ws := t.TempDir()
	oldWd, _ := os.Getwd()
	if err := os.Chdir(ws); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(oldWd)

	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		hasTool := false
		var body struct {
			Messages []Message `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		for _, m := range body.Messages {
			if m.Role == "tool" {
				hasTool = true
			}
		}
		if !hasTool {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c1\",\"type\":\"function\",\"function\":{\"name\":\"write_file\",\"arguments\":\"{\\\"path\\\":\\\"tertulis.txt\\\",\\\"content\\\":\\\"x\\\"}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\n")
		} else {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		}
	}))
	defer up.Close()
	cfg := defaultConfig()
	cfg.BaseURL = up.URL + "/v1"
	cfg.APIKey = "sk-test-1234567890abcdef"
	cfg.Model = "m"
	cfg.AutoApprove = true
	s := &webServer{cfg: cfg, token: "tok_test_1234567890", allowedHosts: map[string]bool{"127.0.0.1:8717": true}, pending: map[string]*pendingApproval{}}
	s.runAutomationTask(automationTask{ID: "auto-x", Prompt: "tulis file", AllowMutations: false})
	if _, err := os.Stat(filepath.Join(ws, "tertulis.txt")); err == nil {
		t.Fatal("BUG: automation allow_mutations=false menulis file walau global auto_approve=true")
	}
}

// GET /api/config saat chat berjalan tidak boleh race dengan runAgent yang
// menyalin/mengubah s.msgs.
func TestConfigReadDuringChatNoRace(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ws := t.TempDir()
	oldWd, _ := os.Getwd()
	if err := os.Chdir(ws); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(oldWd)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for i := 0; i < 5; i++ {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\n")
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			time.Sleep(20 * time.Millisecond)
		}
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer up.Close()
	cfg := defaultConfig()
	cfg.BaseURL = up.URL + "/v1"
	cfg.APIKey = "sk-test-1234567890abcdef"
	cfg.Model = "m"
	cfg.MaxTurns = 2
	s := &webServer{cfg: cfg, token: "tok_test_1234567890", allowedHosts: map[string]bool{"127.0.0.1:8717": true}, pending: map[string]*pendingApproval{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/config", s.handleConfig)
	mux.HandleFunc("/api/chat", s.handleChat)
	h := s.securityMiddleware(mux)
	done := make(chan struct{})
	go func() {
		req := httptest.NewRequest("POST", "/api/chat", strings.NewReader(`{"text":"halo"}`))
		req.Host = "127.0.0.1:8717"
		req.Header.Set("X-Cfcode-Token", "tok_test_1234567890")
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		close(done)
	}()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case <-done:
			return
		case <-deadline:
			t.Fatal("chat tidak selesai")
		default:
			req := httptest.NewRequest("GET", "/api/config", nil)
			req.Host = "127.0.0.1:8717"
			req.Header.Set("X-Cfcode-Token", "tok_test_1234567890")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != 200 {
				t.Fatalf("config code=%d", w.Code)
			}
		}
	}
}

// Redaksi tidak boleh merusak kata biasa yang mengandung "sk-" (mis. task-manager).
func TestFileUndoRestoresOnlyUnchangedResult(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	path := filepath.Join(root, "changed.txt")
	before := []byte("before")
	after := []byte("after")
	if err := os.WriteFile(path, after, 0o600); err != nil {
		t.Fatal(err)
	}
	id := registerFileUndo(path, before, true, after)
	s, _ := newTestWeb(t)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/file/undo", s.handleFileUndo)
	h := s.securityMiddleware(mux)
	w := reqWeb(h, "POST", "/api/file/undo", `{"undo_id":"`+id+`"}`)
	if w.Code != 200 {
		t.Fatalf("undo code=%d body=%s", w.Code, w.Body.String())
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "before" {
		t.Fatalf("restore got=%q err=%v", got, err)
	}
	w = reqWeb(h, "POST", "/api/file/undo", `{"undo_id":"`+id+`"}`)
	if w.Code != 404 {
		t.Fatalf("undo replay code=%d", w.Code)
	}
}

func TestFileUndoRejectsChangedFile(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	path := filepath.Join(root, "changed.txt")
	_ = os.WriteFile(path, []byte("after"), 0o600)
	id := registerFileUndo(path, []byte("before"), true, []byte("after"))
	_ = os.WriteFile(path, []byte("newer"), 0o600)
	s, _ := newTestWeb(t)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/file/undo", s.handleFileUndo)
	h := s.securityMiddleware(mux)
	w := reqWeb(h, "POST", "/api/file/undo", `{"undo_id":"`+id+`"}`)
	if w.Code != 409 {
		t.Fatalf("changed file undo code=%d body=%s", w.Code, w.Body.String())
	}
}

func TestReadGrantForOutsideFileIsSingleUse(t *testing.T) {
	s, _ := newTestWeb(t)
	outside := filepath.Join(t.TempDir(), "private.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/files", s.handleFiles)
	mux.HandleFunc("/api/file", s.handleFile)
	mux.HandleFunc("/api/file/read-grant", s.handleFileReadGrant)
	h := s.securityMiddleware(mux)
	if w := reqWeb(h, "GET", "/api/file?path="+outside+"&confirm=1", ""); w.Code != 403 {
		t.Fatalf("confirm legacy harus ditolak: %d %s", w.Code, w.Body.String())
	}
	w := reqWeb(h, "POST", "/api/file/read-grant", `{"path":"`+outside+`"}`)
	if w.Code != 200 {
		t.Fatalf("grant code=%d %s", w.Code, w.Body.String())
	}
	var grant struct {
		Grant string `json:"grant"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &grant); err != nil || grant.Grant == "" {
		t.Fatalf("grant invalid: %s", w.Body.String())
	}
	w = reqWeb(h, "GET", "/api/file?path="+outside+"&grant="+grant.Grant, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"content":"secret"`) {
		t.Fatalf("approved read failed: %d %s", w.Code, w.Body.String())
	}
	w = reqWeb(h, "GET", "/api/file?path="+outside+"&grant="+grant.Grant, "")
	if w.Code != 403 {
		t.Fatalf("grant harus satu kali: %d %s", w.Code, w.Body.String())
	}
}

func TestReadGrantCannotAuthorizeDifferentPath(t *testing.T) {
	s, _ := newTestWeb(t)
	dir := t.TempDir()
	a := filepath.Join(dir, "a.txt")
	b := filepath.Join(dir, "b.txt")
	_ = os.WriteFile(a, []byte("a"), 0o600)
	_ = os.WriteFile(b, []byte("b"), 0o600)
	grant := s.issueFileReadGrant(a)
	if s.consumeFileReadGrant(grant, b) {
		t.Fatal("grant path mismatch diterima")
	}
	if s.consumeFileReadGrant(grant, a) {
		t.Fatal("grant mismatch harus menghabiskan token")
	}
}

func TestRedactSecretsDoesNotOverredact(t *testing.T) {
	in := "buka task-manager dan disk-usage; ada risk-free juga"
	out := redactSecrets(in)
	if out != in {
		t.Fatalf("teks biasa ikut tersensor: %q", out)
	}
	key := "sk-abcdefghijklmnopqrstuvwxyz0123456789"
	if got := redactSecrets("key " + key); strings.Contains(got, key) {
		t.Fatalf("API key tidak diredaksi: %q", got)
	}
}

// List endpoint mengembalikan [] saat kosong, bukan null.
func TestEmptyListEndpointsReturnEmptyArrays(t *testing.T) {
	s, _ := newTestWeb(t)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/sessions", s.handleSessions)
	mux.HandleFunc("/api/plugins", s.handlePlugins)
	h := s.securityMiddleware(mux)
	if w := reqWeb(h, "GET", "/api/sessions", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"sessions":[]`) {
		t.Fatalf("sessions: code=%d body=%s", w.Code, w.Body.String())
	}
	if w := reqWeb(h, "GET", "/api/plugins", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"plugins":[]`) {
		t.Fatalf("plugins: code=%d body=%s", w.Code, w.Body.String())
	}
}

// Cache plugin global tidak boleh terbawa saat folder plugin berbeda (HOME berubah).
func TestPluginCacheIsolatedPerDir(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if _, _, err := scaffoldPlugin(""); err != nil {
		t.Fatal(err)
	}
	if list := currentPlugins(); len(list) == 0 {
		t.Fatal("plugin pertama harus muncul")
	}
	t.Setenv("HOME", t.TempDir())
	if list := currentPlugins(); len(list) != 0 {
		t.Fatalf("cache plugin bocor antar folder: %d plugin", len(list))
	}
}

// pickAddr dengan port 0 menghasilkan port nyata (bukan :0).
func TestPickAddrPortZero(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("tidak relevan")
	}
	addr := pickAddr("127.0.0.1:0")
	if strings.HasSuffix(addr, ":0") {
		t.Fatalf("pickAddr masih port 0: %s", addr)
	}
	if !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Fatalf("host salah: %s", addr)
	}
}

// API key dengan baris baru / NUL ditolak agar header Authorization tetap valid.
func TestConfigRejectsAPIKeyWithControlChars(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s := &webServer{cfg: defaultConfig(), token: "tok_test_1234567890", allowedHosts: map[string]bool{"127.0.0.1:8717": true}, pending: map[string]*pendingApproval{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/config", s.handleConfig)
	h := s.securityMiddleware(mux)
	// Catatan: \u0000 di tengah JSON ditolak decoder lebih awal ("body JSON tidak valid").
	for _, bad := range []string{"sk-abc\ndef", "sk-abc\rdef"} {
		body := `{"api_key":` + strconv.Quote(bad) + `}`
		w := reqWeb(h, "POST", "/api/config", body)
		if w.Code != 400 || !strings.Contains(w.Body.String(), "API key mengandung karakter tidak valid") {
			t.Fatalf("api_key %q harus ditolak 400, dapat code=%d body=%s", bad, w.Code, w.Body.String())
		}
	}
	if w := reqWeb(h, "POST", "/api/config", `{"api_key":"sk-valid-1234567890"}`); w.Code != 200 {
		t.Fatalf("api_key valid harus 200, dapat %d %s", w.Code, w.Body.String())
	}
}

// Nama sesi dengan karakter di luar [A-Za-z0-9._-] ditolak (cegah header
// injection lewat Content-Disposition dan nama file aneh).
func TestValidSessionNameRejectsUnsafeChars(t *testing.T) {
	bad := []string{"session-x\nX-Injected: yes.json", "session-quote\"test.json", "session-x y.json", "session-x;y.json", "session-../x.json", "../session-x.json", "session-x.json\x00"}
	for _, n := range bad {
		if _, ok := validSessionName(n); ok {
			t.Errorf("validSessionName(%q) harus false", n)
		}
	}
	good := []string{"session-20261224-031931-3154b3.json", "session-quote_test.json", "session-a.b-c_d.json"}
	for _, n := range good {
		if _, ok := validSessionName(n); !ok {
			t.Errorf("validSessionName(%q) harus true", n)
		}
	}
}

// readLineCtx setelah EOF mengembalikan error, tidak menggantung.
func TestReadLineCtxAfterEOF(t *testing.T) {
	lineReaderOnce = sync.Once{}
	lineReaderCh = make(chan lineResult, 1)
	lineReaderErr = nil
	lineReaderMu = sync.Mutex{}
	lineReaderMu.Lock()
	lineReaderErr = fmt.Errorf("EOF")
	lineReaderMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	start := time.Now()
	_, err := readLineCtx(ctx)
	if err == nil {
		t.Fatal("harus error setelah EOF")
	}
	if time.Since(start) > 500*time.Millisecond {
		t.Fatalf("menggantung: %v", time.Since(start))
	}
}

// Satu percakapan Web (beberapa pesan berturut-turut) menimpa SATU file sesi,
// bukan membuat file baru tiap pesan.
func TestWebChatReusesSingleSessionFile(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ws := t.TempDir()
	oldWd, _ := os.Getwd()
	if err := os.Chdir(ws); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(oldWd)

	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer up.Close()
	cfg := defaultConfig()
	cfg.BaseURL = up.URL + "/v1"
	cfg.APIKey = "sk-test"
	cfg.Model = "m"
	cfg.MaxTurns = 2
	s := &webServer{cfg: cfg, token: "tok_test_1234567890", allowedHosts: map[string]bool{"127.0.0.1:8717": true}, pending: map[string]*pendingApproval{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/chat", s.handleChat)
	mux.HandleFunc("/api/sessions", s.handleSessions)
	mux.HandleFunc("/api/reset", s.handleReset)
	h := s.securityMiddleware(mux)

	for i := 1; i <= 3; i++ {
		w := reqWeb(h, "POST", "/api/chat", fmt.Sprintf(`{"text":"pesan %d"}`, i))
		if w.Code != 200 {
			t.Fatalf("chat %d: code=%d body=%s", i, w.Code, w.Body.String())
		}
	}
	dir, err := sessionDir()
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "session-") && strings.HasSuffix(e.Name(), ".json") {
			files = append(files, e.Name())
		}
	}
	if len(files) != 1 {
		t.Fatalf("3 pesan dalam satu percakapan harus 1 file sesi, dapat %d: %v", len(files), files)
	}
	if s.sessionName != files[0] {
		t.Fatalf("sessionName=%q tidak sama dengan file %q", s.sessionName, files[0])
	}
	b, err := os.ReadFile(filepath.Join(dir, files[0]))
	if err != nil {
		t.Fatal(err)
	}
	var msgs []Message
	if err := json.Unmarshal(b, &msgs); err != nil {
		t.Fatal(err)
	}
	userCount := 0
	for _, m := range msgs {
		if m.Role == "user" {
			userCount++
		}
	}
	if userCount != 3 {
		t.Fatalf("file sesi harus memuat 3 pesan user, dapat %d", userCount)
	}

	// /api/reset (Sesi baru) → chat berikutnya membuat file sesi baru.
	if w := reqWeb(h, "POST", "/api/reset", "{}"); w.Code != 200 {
		t.Fatalf("reset: code=%d", w.Code)
	}
	if w := reqWeb(h, "POST", "/api/chat", `{"text":"percakapan baru"}`); w.Code != 200 {
		t.Fatalf("chat baru: code=%d body=%s", w.Code, w.Body.String())
	}
	entries, _ = os.ReadDir(dir)
	after := 0
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "session-") && strings.HasSuffix(e.Name(), ".json") {
			after++
		}
	}
	if after != 2 {
		t.Fatalf("percakapan baru harus membuat file sesi baru (total 2), dapat %d", after)
	}
}

// saveSession dengan nama sama menimpa file yang sama; nama tidak valid → file baru.
func TestSaveSessionSameNameOverwrites(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	msgs := []Message{{Role: "user", Content: "satu"}}
	p1, err := saveSession("", msgs)
	if err != nil {
		t.Fatal(err)
	}
	msgs = append(msgs, Message{Role: "assistant", Content: "ok"}, Message{Role: "user", Content: "dua"})
	p2, err := saveSession(filepath.Base(p1), msgs)
	if err != nil {
		t.Fatal(err)
	}
	if p1 != p2 {
		t.Fatalf("nama sama harus menimpa file yang sama: %s vs %s", p1, p2)
	}
	dir, _ := sessionDir()
	entries, _ := os.ReadDir(dir)
	n := 0
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".json") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("harus 1 file sesi, dapat %d", n)
	}
	// nama tidak valid jatuh ke file baru
	p3, err := saveSession("../evil.json", msgs)
	if err != nil {
		t.Fatal(err)
	}
	if p3 == p1 {
		t.Fatalf("nama tidak valid harus membuat file baru, tetapi menimpa %s", p1)
	}
}

// handleSessionDelete saat busy harus menolak 409 TANPA mengubah sesi aktif.
func TestSessionDeleteBusyDoesNotMutateActive(t *testing.T) {
	s, _ := newTestWeb(t)
	name := "session-20261225-000000-busy.json"
	writeTestSession(t, name, []Message{{Role: "user", Content: "halo"}})
	s.sessionName = name
	s.msgs = []Message{{Role: "user", Content: "halo"}}
	s.busy = true
	mux := http.NewServeMux()
	mux.HandleFunc("/api/sessions/delete", s.handleSessionDelete)
	h := s.securityMiddleware(mux)
	w := reqWeb(h, "POST", "/api/sessions/delete", fmt.Sprintf(`{"name":%q}`, name))
	if w.Code != 409 {
		t.Fatalf("harus 409 saat busy, dapat %d body=%s", w.Code, w.Body.String())
	}
	if s.sessionName != name || len(s.msgs) != 1 {
		t.Fatalf("state sesi aktif berubah saat busy: name=%q msgs=%d", s.sessionName, len(s.msgs))
	}
}

// /api/models dan /api/backends menolak method selain GET dengan 405.
func TestModelsAndBackendsRejectNonGet(t *testing.T) {
	s, _ := newTestWeb(t)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/models", s.handleModels)
	mux.HandleFunc("/api/backends", s.handleBackends)
	h := s.securityMiddleware(mux)
	for _, path := range []string{"/api/models", "/api/backends"} {
		for _, m := range []string{"POST", "PUT", "DELETE"} {
			if w := reqWeb(h, m, path, "{}"); w.Code != 405 {
				t.Fatalf("%s %s harus 405, dapat %d", m, path, w.Code)
			}
		}
	}
}

// Nama plugin sangat panjang dibatasi 64 karakter (tidak error 500 ENAMETOOLONG).
func TestScaffoldPluginNameLengthLimited(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	long := strings.Repeat("abc", 100)
	name, dir, err := scaffoldPlugin(long)
	if err != nil {
		t.Fatalf("nama panjang harus tetap berhasil, err=%v", err)
	}
	if len(name) > 64 {
		t.Fatalf("nama plugin tidak dibatasi: %d", len(name))
	}
	if _, err := os.Stat(filepath.Join(dir, "plugin.json")); err != nil {
		t.Fatalf("folder plugin tidak dibuat: %v", err)
	}
}

// Output tool di SSE/terminals diredaksi dari rahasia aktif.
func TestToolResultOutputRedactedInSSEAndTerminals(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ws := t.TempDir()
	oldWd, _ := os.Getwd()
	if err := os.Chdir(ws); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(oldWd)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		var body struct {
			Messages []Message `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		hasTool := false
		for _, m := range body.Messages {
			if m.Role == "tool" {
				hasTool = true
			}
		}
		if !hasTool {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c1\",\"type\":\"function\",\"function\":{\"name\":\"run_command\",\"arguments\":\"{\\\"command\\\":\\\"echo sk-supersecret1234567890\\\"}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\n")
		} else {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		}
	}))
	defer up.Close()
	cfg := defaultConfig()
	cfg.BaseURL = up.URL + "/v1"
	cfg.APIKey = "sk-supersecret1234567890"
	cfg.Model = "m"
	cfg.MaxTurns = 3
	cfg.AutoApprove = true
	setActiveSecrets(cfg.APIKey)
	s := &webServer{cfg: cfg, token: "tok_test_1234567890", allowedHosts: map[string]bool{"127.0.0.1:8717": true}, pending: map[string]*pendingApproval{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/chat", s.handleChat)
	h := s.securityMiddleware(mux)
	w := reqWeb(h, "POST", "/api/chat", `{"text":"jalankan"}`)
	if w.Code != 200 {
		t.Fatalf("chat code=%d", w.Code)
	}
	if strings.Contains(w.Body.String(), "sk-supersecret1234567890") {
		t.Fatalf("rahasia bocor di SSE: %s", w.Body.String())
	}
	s.mu.Lock()
	terms := append([]termEntry(nil), s.terminals...)
	s.mu.Unlock()
	for _, te := range terms {
		if strings.Contains(te.Output, "sk-supersecret1234567890") {
			t.Fatalf("rahasia bocor di terminals: %s", te.Output)
		}
	}
}
