package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSSESparseIndexThenIndexlessKeepsAllCalls(t *testing.T) {
	res := chatResult{}
	calls := map[int]*ToolCall{}
	order := []int{}
	last := -1
	frames := []string{
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a\"}"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":2,"id":"call_b","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"b\"}"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"id":"call_c","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"c\"}"}}]}}]}`,
	}
	for _, fr := range frames {
		if !handleSSEPayload(fr, &res, calls, &order, &last, nil) {
			t.Fatalf("payload gagal: %s", fr)
		}
	}
	for _, i := range order {
		res.ToolCalls = append(res.ToolCalls, *calls[i])
	}
	got := map[string]string{}
	for _, c := range res.ToolCalls {
		got[c.ID] = c.Function.Arguments
	}
	if len(got) != 3 || got["call_a"] == "" || got["call_b"] == "" || got["call_c"] == "" {
		t.Fatalf("tool call hilang/tergabung: %v", got)
	}
	if got["call_b"] != `{"path":"b"}` || got["call_c"] != `{"path":"c"}` {
		t.Fatalf("argumen tercampur: %v", got)
	}
}

func TestSSEUsageOnlyStreamReturnsError(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":0,\"total_tokens\":1}}\n\n"))
	}))
	defer up.Close()
	cfg := defaultConfig()
	cfg.BaseURL = up.URL
	cfg.APIKey = "sk-test-1234567890abcdef"
	_, err := chatStream(context.Background(), cfg, []Message{{Role: "user", Content: "hi"}}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "stream berakhir tanpa jawaban") {
		t.Fatalf("stream tanpa jawaban harus error, dapat %v", err)
	}
}

// Stream terputus mid-jawaban: potongan yang sudah tampil di UI harus ikut
// tersimpan di konteks (tidak rollback hilang).
func TestAgentKeepsPartialAnswerOnCutStream(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"PARTIAL-ANSWER\"}}]}\n\n")
		fl.Flush()
		hj, ok := w.(http.Hijacker)
		if !ok {
			return
		}
		conn, _, err := hj.Hijack()
		if err == nil {
			conn.Close()
		}
	}))
	defer up.Close()
	msgs := []Message{{Role: "user", Content: "halo"}}
	_, _, err := runAgent(context.Background(), testCfg(up.URL), &msgs, nil, nil)
	if err == nil {
		t.Fatal("stream putus harus error")
	}
	last := msgs[len(msgs)-1]
	if last.Role != "assistant" || last.Content != "PARTIAL-ANSWER" {
		t.Fatalf("jawaban parsial hilang setelah rollback: %+v", msgs)
	}
}

type failingSSEWriter struct {
	header http.Header
	calls  int
	fail   bool
}

func (f *failingSSEWriter) Header() http.Header {
	if f.header == nil {
		f.header = http.Header{}
	}
	return f.header
}
func (f *failingSSEWriter) WriteHeader(int) {}
func (f *failingSSEWriter) Flush()          {}
func (f *failingSSEWriter) Write(p []byte) (int, error) {
	f.calls++
	if f.fail {
		return 0, errors.New("client mati")
	}
	return len(p), nil
}

// Client SSE macet/error saat emit → busy harus dilepas dengan cancel turn.
func TestEmitSSEWriteErrorCancelsTurn(t *testing.T) {
	s := &webServer{token: "tok", allowedHosts: map[string]bool{}}
	ctx, cancel := context.WithCancel(context.Background())
	s.abort = cancel
	defer cancel()
	w := &failingSSEWriter{fail: true}
	s.emitSSE(w, w, "delta", map[string]any{"text": "x"})
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("cancel tidak dipanggil saat write SSE gagal")
	}
}
