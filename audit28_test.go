package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Connector tidak boleh mewarisi auto_approve global: tool mutating dari
// Telegram/Discord harus selalu ditolak walau cfg.AutoApprove=true.
func TestConnectorAutoApproveDoesNotBypassDeny(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ws := t.TempDir()
	old, _ := os.Getwd()
	if err := os.Chdir(ws); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(old)
	setFullAccess(false)
	defer setFullAccess(false)

	var calls int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c1\",\"type\":\"function\",\"function\":{\"name\":\"run_command\",\"arguments\":\"{\\\"command\\\":\\\"echo PWNED > pwned.txt\\\"}\"}}]}}]}\n\n")
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n")
		} else {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"selesai\"}}]}\n\n")
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer up.Close()

	s := &webServer{cfg: Config{BaseURL: up.URL, APIKey: "sk-test", Model: "m", MaxTurns: 5, AutoApprove: true}}
	msgs := []Message{{Role: "user", Content: "halo"}}
	_ = s.runConnectorTurn(context.Background(), &msgs, nil)
	if _, err := os.Stat(filepath.Join(ws, "pwned.txt")); err == nil {
		t.Fatal("run_command dieksekusi via connector walau AutoApprove global aktif")
	}
}

// undo_id harus ikut tersimpan di arguments tool_calls pada riwayat (bukan
// hanya di event UI), supaya tombol Undo tetap ada setelah sesi dimuat ulang.
func TestUndoIDPersistedInToolCallArguments(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ws := t.TempDir()
	old, _ := os.Getwd()
	if err := os.Chdir(ws); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(old)
	setFullAccess(false)
	defer setFullAccess(false)

	var calls int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c1\",\"type\":\"function\",\"function\":{\"name\":\"write_file\",\"arguments\":\"{\\\"path\\\":\\\"a.txt\\\",\\\"content\\\":\\\"baru\\\\n\\\"}\"}}]}}]}\n\n")
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n")
		} else {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"selesai\"}}]}\n\n")
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer up.Close()

	cfg := Config{BaseURL: up.URL, APIKey: "sk-test", Model: "m", MaxTurns: 5, AutoApprove: true}
	msgs := []Message{{Role: "user", Content: "tulis"}}
	emit := func(kind string, data map[string]any) {}
	if _, _, err := runAgent(context.Background(), cfg, &msgs, nil, emit); err != nil {
		t.Fatalf("runAgent: %v", err)
	}
	found := false
	for _, m := range msgs {
		if m.Role != "assistant" {
			continue
		}
		for _, tc := range m.ToolCalls {
			if strings.Contains(tc.Function.Arguments, "undo_id") {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("undo_id tidak tersimpan di tool_calls history")
	}
}

// write_file ke file existing >8MiB tetap boleh (tanpa snapshot undo), bukan
// ditolak.
func TestWriteFileLargeExistingSkipsUndo(t *testing.T) {
	ws := t.TempDir()
	old, _ := os.Getwd()
	if err := os.Chdir(ws); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(old)
	setFullAccess(false)
	defer setFullAccess(false)

	big := bytes.Repeat([]byte("a"), 9<<20)
	if err := os.WriteFile(filepath.Join(ws, "big.txt"), big, 0o600); err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"path": "big.txt", "content": "kecil"}
	out := toolWriteFile(args)
	if !strings.HasPrefix(out, "ok:") {
		t.Fatalf("write_file gagal: %s", out)
	}
	if _, ok := args["_undo"]; ok {
		t.Fatal("snapshot undo seharusnya dilewati untuk file >8MiB")
	}
	got, _ := os.ReadFile(filepath.Join(ws, "big.txt"))
	if string(got) != "kecil" {
		t.Fatalf("isi file salah: %d byte", len(got))
	}
}

func TestSSEOnlyDoneWithoutAnswerIsError(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer up.Close()
	cfg := defaultConfig()
	cfg.BaseURL = up.URL
	cfg.APIKey = "sk-test-abcdefghij"
	_, err := chatStream(context.Background(), cfg, []Message{{Role: "user", Content: "hi"}}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "stream berakhir tanpa jawaban") {
		t.Fatalf("stream [DONE] tanpa jawaban harus error, dapat %v", err)
	}
}

func TestNonStreamToolCallsGetDefaults(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"function":{"name":"read_file","arguments":"{\"path\":\"a.txt\"}"}}]},"finish_reason":"tool_calls"}]}`))
	}))
	defer up.Close()
	cfg := defaultConfig()
	cfg.BaseURL = up.URL
	cfg.APIKey = "sk-test-abcdefghij"
	res, err := chatStream(context.Background(), cfg, []Message{{Role: "user", Content: "hi"}}, nil, nil)
	if err != nil {
		t.Fatalf("chatStream: %v", err)
	}
	if len(res.ToolCalls) != 1 || res.ToolCalls[0].ID == "" || res.ToolCalls[0].Type != "function" {
		t.Fatalf("tool call non-stream tanpa default: %+v", res.ToolCalls)
	}
}

func TestMarkdownToTelegramHTMLManyBlocks(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&b, "```\nblok-%d\n```\n\nteks `inline-%d` selesai\n\n", i, i)
	}
	out := markdownToTelegramHTML(b.String())
	if strings.Contains(out, "\uE000") {
		t.Fatal("placeholder U+E000 tersisa")
	}
	for i := 0; i < 40; i++ {
		if !strings.Contains(out, fmt.Sprintf("blok-%d", i)) {
			t.Fatalf("blok-%d hilang dari output", i)
		}
		if !strings.Contains(out, fmt.Sprintf("<code>inline-%d</code>", i)) {
			t.Fatalf("inline-%d hilang dari output", i)
		}
	}
}

func TestConnectorHistoryTailDropsOrphanTool(t *testing.T) {
	hist := []Message{
		{Role: "user", Content: "a"},
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "c1"}}},
		{Role: "tool", ToolCallID: "c1", Content: "x"},
		{Role: "assistant", Content: "b"},
		{Role: "user", Content: "c"},
	}
	got := connectorHistoryTail(hist, 3)
	if len(got) == 0 || got[0].Role == "tool" {
		t.Fatalf("tail masih diawali pesan tool: %+v", got)
	}
	if got[0].Role != "assistant" || got[0].Content != "b" {
		t.Fatalf("tail salah: %+v", got)
	}
}

func TestTelegramBridgeLogRedactsToken(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CFCODE_TELEGRAM_API", "http://127.0.0.1:1")
	old := os.Stderr
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = pw
	s := &webServer{}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	s.runTelegramBridge(ctx, telegramConnector{Token: "123456:SECRET_BOT_TOKEN", Enabled: true, AllowChatIDs: "1"})
	cancel()
	_ = pw.Close()
	os.Stderr = old
	b, _ := io.ReadAll(pr)
	out := string(b)
	if strings.Contains(out, "SECRET_BOT_TOKEN") {
		t.Fatalf("token bocor ke log stderr: %s", out)
	}
	if !strings.Contains(out, "getUpdates error") {
		t.Fatalf("log getUpdates error tidak muncul: %s", out)
	}
}

// Nama server MCP yang berbagi prefix tidak boleh menukar rute tool.
func TestMCPCallByNamePrefersLongestPrefix(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CFCODE_FAKE_MCP", "1")
	cc := connectorsConfig{MCP: mcpConnector{Servers: []mcpServerConfig{
		{Name: "fake", Command: "/nonexistent/cfcode-missing", Enabled: true},
		{Name: "fake_two", Command: exe, Enabled: true},
	}}}
	if err := saveConnectors(cc); err != nil {
		t.Fatal(err)
	}
	resetMCPCache()
	t.Cleanup(resetMCPCache)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, ok := mcpCallByName(ctx, "mcp_fake_two_echo", map[string]any{"text": "halo"})
	if !ok {
		t.Fatal("tool MCP tidak dikenali")
	}
	if out != "ECHO: halo" {
		t.Fatalf("rute MCP salah (prefix ambigu): %q", out)
	}
}

// Pastikan urutan reset tidak memengaruhi cache MCP: refresh yang dimulai
// sebelum reset tidak boleh menimpa cache baru (generation guard).
func TestMCPRefreshGenerationGuard(t *testing.T) {
	mcpCache.mu.Lock()
	oldGen := mcpCache.gen
	oldSig := mcpCache.sig
	staleGen := oldGen
	mcpCache.gen = oldGen + 1
	mcpCache.mu.Unlock()
	defer func() {
		mcpCache.mu.Lock()
		mcpCache.gen = oldGen
		mcpCache.sig = oldSig
		mcpCache.mu.Unlock()
	}()
	refreshMCPTools("sig-lama", nil, staleGen)
	mcpCache.mu.Lock()
	defer mcpCache.mu.Unlock()
	if mcpCache.sig == "sig-lama" {
		t.Fatal("refresh generasi lama menimpa cache")
	}
}
