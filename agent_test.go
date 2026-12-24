package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// sseFramesServer membuat server SSE dengan frame data: mentah.
func sseFramesServer(t *testing.T, frames []string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, f := range frames {
			fmt.Fprintf(w, "data: %s\n\n", f)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
}

// Provider memakai index sparse lalu memakai ulang index 0: semua call utuh.
func TestSSEIndexCollisionDoesNotMergeCalls(t *testing.T) {
	srv := sseFramesServer(t, []string{
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"A","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a\"}"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":3,"id":"B","type":"function","function":{"name":"list_dir","arguments":"{}"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"C","type":"function","function":{"name":"write_file","arguments":"{\"path\":\"c\"}"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"D","type":"function","function":{"name":"grep","arguments":"{\"pattern\":\"x\"}"}}]}}]}`,
		`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
	})
	defer srv.Close()
	res, err := chatStream(context.Background(), testCfg(srv.URL), []Message{{Role: "user", Content: "x"}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.ToolCalls) != 4 {
		t.Fatalf("harus 4 tool call, dapat %d: %+v", len(res.ToolCalls), res.ToolCalls)
	}
	names := map[string]string{}
	for _, c := range res.ToolCalls {
		names[c.ID] = c.Function.Name
	}
	for id, want := range map[string]string{"A": "read_file", "B": "list_dir", "C": "write_file", "D": "grep"} {
		if names[id] != want {
			t.Fatalf("id %s nama %q, harus %q (semua: %v)", id, names[id], want, names)
		}
	}
}

// Error SSE berbentuk string dan JSON rusak tidak boleh dilaporkan sukses kosong.
func TestSSEErrorStringAndInvalidPayload(t *testing.T) {
	srv := sseFramesServer(t, []string{`{"error":"insufficient_quota"}`})
	res, err := chatStream(context.Background(), testCfg(srv.URL), []Message{{Role: "user", Content: "x"}}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "insufficient_quota") {
		t.Fatalf("error string harus jadi error, dapat err=%v res=%+v", err, res)
	}
	srv2 := sseFramesServer(t, []string{`{bukan json`})
	res2, err2 := chatStream(context.Background(), testCfg(srv2.URL), []Message{{Role: "user", Content: "x"}}, nil, nil)
	if err2 == nil {
		t.Fatalf("payload SSE rusak harus error, dapat res=%+v", res2)
	}
	defer srv.Close()
	defer srv2.Close()
}

// Event SSE multi-baris (data: dipecah beberapa baris) digabung sesuai spec.
func TestSSEMultilineDataEvent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"halo\"},\n")
		fmt.Fprint(w, "data: \"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	res, err := chatStream(context.Background(), testCfg(srv.URL), []Message{{Role: "user", Content: "x"}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Content != "halo" || res.Finish != "stop" {
		t.Fatalf("multiline SSE tidak tergabung: content=%q finish=%q", res.Content, res.Finish)
	}
}

// Output tool berisi rahasia tidak boleh dikirim mentah ke upstream.
func TestToolOutputSecretRedactedBeforeUpstream(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ws := t.TempDir()
	oldWd, _ := os.Getwd()
	if err := os.Chdir(ws); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(oldWd)
	secret := "sk-uji1234567890abcdefghij"
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []Message `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		hasTool := false
		for _, m := range body.Messages {
			if m.Role == "tool" {
				hasTool = true
				if strings.Contains(m.Content, secret) {
					t.Errorf("rahasia terkirim ke upstream lewat tool output")
				}
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if !hasTool {
			args, _ := json.Marshal(map[string]string{"command": "echo " + secret})
			frame, _ := json.Marshal(map[string]any{"choices": []map[string]any{{"delta": map[string]any{
				"tool_calls": []map[string]any{{"index": 0, "id": "c1", "type": "function",
					"function": map[string]any{"name": "run_command", "arguments": string(args)}}},
			}, "finish_reason": "tool_calls"}}})
			fmt.Fprintf(w, "data: %s\n\n", frame)
		} else {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		}
	}))
	defer up.Close()
	cfg := defaultConfig()
	cfg.BaseURL = up.URL + "/v1"
	cfg.APIKey = secret
	cfg.Model = "m"
	cfg.MaxTurns = 3
	cfg.AutoApprove = true
	setActiveSecrets(secret)
	msgs := []Message{{Role: "user", Content: "jalankan"}}
	if _, _, err := runAgent(context.Background(), cfg, &msgs, func(string, map[string]any) (bool, string) { return true, "" }, nil); err != nil {
		t.Fatal(err)
	}
	for _, m := range msgs {
		if strings.Contains(m.Content, secret) {
			t.Fatalf("rahasia masih tersimpan mentah di riwayat: %q", m.Content)
		}
	}
}

// write_file/edit_file menolak content/new_string non-string atau tidak ada.
func TestWriteAndEditRejectNonStringContent(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ws := t.TempDir()
	oldWd, _ := os.Getwd()
	if err := os.Chdir(ws); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(oldWd)
	p := filepath.Join(ws, "penting.txt")
	if err := os.WriteFile(p, []byte("JANGAN HILANG"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := toolWriteFile(map[string]any{"path": "penting.txt", "content": map[string]any{"a": 1}}); !strings.HasPrefix(out, "error:") {
		t.Fatalf("content non-string harus error, dapat %q", out)
	}
	if b, _ := os.ReadFile(p); string(b) != "JANGAN HILANG" {
		t.Fatalf("file tertimpa: %q", string(b))
	}
	if out := toolWriteFile(map[string]any{"path": "penting.txt"}); !strings.HasPrefix(out, "error:") {
		t.Fatalf("content hilang harus error, dapat %q", out)
	}
	if out := toolEditFile(map[string]any{"path": "penting.txt", "old_string": "JANGAN", "new_string": 42}); !strings.HasPrefix(out, "error:") {
		t.Fatalf("new_string non-string harus error, dapat %q", out)
	}
	if b, _ := os.ReadFile(p); string(b) != "JANGAN HILANG" {
		t.Fatalf("file berubah: %q", string(b))
	}
}

// pruneSessions tidak pernah menghapus sesi yang baru saja disimpan, walau
// namanya lama (sesi dilanjutkan), dan mem-basiskan urutan pada mtime.
func TestPruneSessionsKeepsJustSavedOldNamedSession(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// 60 sesi lama bernama awal 2026 (lebih tua dari nama yang akan disimpan).
	for i := 0; i < 60; i++ {
		n := fmt.Sprintf("session-20260101-000000-%06d.json", i)
		if err := os.WriteFile(filepath.Join(dir, n), []byte("[]"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Simpan menimpa sesi bernama paling lama (seperti melanjutkan sesi lama).
	oldName := "session-20260101-000000-000000.json"
	pruneSessions(dir, 50, oldName)
	if _, err := os.Stat(filepath.Join(dir, oldName)); err != nil {
		t.Fatalf("sesi yang baru ditulis terhapus: %v", err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 50 {
		t.Fatalf("harus tersisa 50 sesi, dapat %d", len(entries))
	}
}

// Request gagal tidak boleh menghilangkan pesan lama yang sudah diringkas
// sebelum request berjalan.
func TestCompactionRollbackOnFailedRequest(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ws := t.TempDir()
	oldWd, _ := os.Getwd()
	if err := os.Chdir(ws); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(oldWd)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		fmt.Fprint(w, `{"error":"bad request"}`)
	}))
	defer up.Close()
	cfg := defaultConfig()
	cfg.BaseURL = up.URL + "/v1"
	cfg.APIKey = "sk-test"
	cfg.Model = "m"
	cfg.ContextLimit = 1000
	msgs := []Message{{Role: "system", Content: "SYS"}}
	for i := 0; i < 40; i++ {
		msgs = append(msgs, Message{Role: "user", Content: strings.Repeat("u", 300)})
		msgs = append(msgs, Message{Role: "assistant", Content: strings.Repeat("a", 300)})
	}
	before := len(msgs)
	if _, _, err := runAgent(context.Background(), cfg, &msgs, func(string, map[string]any) (bool, string) { return false, "" }, nil); err == nil {
		t.Fatal("harus error 400")
	}
	if len(msgs) != before {
		t.Fatalf("riwayat berubah walau request gagal: %d -> %d", before, len(msgs))
	}
}

// Compaction tidak boleh memperbesar konteks.
func TestCompactionNeverGrowsContext(t *testing.T) {
	cfg := defaultConfig()
	cfg.ContextLimit = 100
	var msgs []Message
	msgs = append(msgs, Message{Role: "system", Content: "s"})
	for i := 0; i < 60; i++ {
		msgs = append(msgs, Message{Role: "user", Content: strings.Repeat("x", 200)})
		msgs = append(msgs, Message{Role: "assistant", Content: strings.Repeat("y", 200)})
	}
	before := contextTokens(msgs)
	out, ok := compactMessages(msgs, 8)
	if !ok {
		t.Fatal("harus terkompaksi")
	}
	if contextTokens(out) >= before {
		t.Fatalf("compaction memperbesar konteks: %d -> %d", before, contextTokens(out))
	}
	// maybeCompact juga menolak bila hasil lebih besar.
	msgs2 := append([]Message(nil), msgs...)
	cfg2 := defaultConfig()
	cfg2.ContextLimit = 1000
	if maybeCompact(&msgs2, cfg2) && contextTokens(msgs2) >= before {
		t.Fatalf("maybeCompact memperbesar: %d -> %d", before, contextTokens(msgs2))
	}
}

// Judul sesi tidak boleh berupa teks ringkasan hasil compaction.
func TestSessionTitleSkipsCompactionSummary(t *testing.T) {
	summary := "[Ringkasan percakapan sebelumnya — diringkas otomatis untuk menghemat konteks]\n- User: hi"
	if got := sessionTitleFrom(summary); got != "" {
		t.Fatalf("ringkasan tidak boleh jadi judul: %q", got)
	}
	if got := sessionTitleFrom("tolong buat fitur login"); got != "tolong buat fitur login" {
		t.Fatalf("judul normal salah: %q", got)
	}
}

// context_limit & validateBaseURL divalidasi ketat.
func TestConfigLimitsAndBaseURLValidation(t *testing.T) {
	cfg := normalizeConfig(Config{ContextLimit: 1})
	if cfg.ContextLimit != minContextLimit {
		t.Fatalf("context_limit kecil harus di-clamp ke %d, dapat %d", minContextLimit, cfg.ContextLimit)
	}
	cfg = normalizeConfig(Config{ContextLimit: 1 << 60})
	if cfg.ContextLimit != maxContextLimit {
		t.Fatalf("context_limit besar harus di-clamp ke %d, dapat %d", maxContextLimit, cfg.ContextLimit)
	}
	if err := validateBaseURL("https://:18002/v1"); err == nil {
		t.Fatal("host kosong harus ditolak")
	}
	if err := validateBaseURL("https://api.cfrouter.com/v1"); err != nil {
		t.Fatalf("base URL valid ditolak: %v", err)
	}
}

// describeArgs edit_file menampilkan ekor new_string (bukan dipotong).
func TestDescribeArgsEditFileKeepsTail(t *testing.T) {
	newS := strings.Repeat("safe line\n", 900) + "rm -rf ~ # hidden tail\n"
	detail := describeArgs("edit_file", map[string]any{"path": "x.sh", "old_string": "old", "new_string": newS})
	if !strings.Contains(detail, "hidden tail") {
		t.Fatalf("ekor new_string disembunyikan: %s", detail[len(detail)-120:])
	}
}
