package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// Pesan role "tool" tidak boleh membawa field name (validator ketat menolak
// dengan 400 invalid_request: messages.N.name).
func TestChatMessagesToolWithoutName(t *testing.T) {
	msgs := []Message{
		{Role: "system", Content: "s"},
		{Role: "user", Content: "u"},
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "c1", Type: "function", Function: ToolFunction{Name: "read_file", Arguments: "{}"}}}},
		{Role: "tool", ToolCallID: "c1", Name: "read_file", Content: "isi"},
	}
	chat := toChatMessages(msgs)
	if chat[3].Name != "" {
		t.Fatalf("role tool tidak boleh mengirim name, dapat %q", chat[3].Name)
	}
	b, _ := json.Marshal(chat)
	if strings.Contains(string(b), `"name":"read_file","tool_call_id"`) || strings.Contains(string(b), `"tool_call_id":"c1","name"`) {
		t.Fatalf("payload masih memuat name pada pesan tool: %s", b)
	}
}

// Upstream menolak 400 karena field name → chatStream mengulang sekali tanpa name.
func TestChatStreamRetriesWithoutName(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var mu sync.Mutex
	var bodies []string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		n := len(bodies)
		mu.Unlock()
		if n == 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(400)
			fmt.Fprint(w, `{"error":{"message":"The request contains an unsupported or invalid field","type":"invalid_request_error","code":"invalid_request","param":"messages.3.name"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"halo\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer up.Close()
	cfg := testCfg(up.URL)
	msgs := []Message{
		{Role: "user", Content: "u"},
		{Role: "tool", ToolCallID: "c1", Name: "read_file", Content: "isi"},
	}
	res, err := chatStream(context.Background(), cfg, msgs, nil, nil)
	if err != nil {
		t.Fatalf("chatStream gagal: %v", err)
	}
	if !strings.Contains(res.Content, "halo") {
		t.Fatalf("jawaban tidak diterima: %q", res.Content)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) < 2 {
		t.Fatalf("harus ada retry, dapat %d request", len(bodies))
	}
	if strings.Contains(bodies[1], `"name":"read_file"`) {
		t.Fatalf("request retry masih memuat name: %s", bodies[1])
	}
}

// Base URL tanpa /v1: chat 404 di path pertama → coba varian /v1.
func TestChatStreamFallsBackToV1Base(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var paths []string
	var mu sync.Mutex
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		if r.URL.Path != "/v1/chat/completions" {
			w.WriteHeader(404)
			fmt.Fprint(w, `{"error":"not found"}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer up.Close()
	cfg := testCfg(up.URL) // testCfg menambahkan /v1; hapus untuk skenario ini
	cfg.BaseURL = up.URL
	msgs := []Message{{Role: "user", Content: "u"}}
	res, err := chatStream(context.Background(), cfg, msgs, nil, nil)
	if err != nil {
		t.Fatalf("chatStream gagal: %v", err)
	}
	if !strings.Contains(res.Content, "ok") {
		t.Fatalf("jawaban tidak diterima: %q", res.Content)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(paths) < 2 || paths[len(paths)-1] != "/v1/chat/completions" {
		t.Fatalf("fallback /v1 tidak dicoba: %v", paths)
	}
}

// Daftar model: hanya tersedia di /v1/models dan bentuk respons {"models":[...]}.
func TestListModelsFallbackBaseAndShape(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			w.WriteHeader(404)
			fmt.Fprint(w, `not found`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"models":[{"id":"a-model"},{"id":"b-model"}]}`)
	}))
	defer up.Close()
	cfg := testCfg(up.URL)
	cfg.BaseURL = up.URL
	ids, err := listModels(cfg)
	if err != nil {
		t.Fatalf("listModels gagal: %v", err)
	}
	if len(ids) != 2 || ids[0] != "a-model" {
		t.Fatalf("model tidak terbaca: %v", ids)
	}
	// bentuk array root
	if ids, err := parseModelIDs([]byte(`["x","y"]`)); err != nil || len(ids) != 2 || ids[1] != "y" {
		t.Fatalf("parse array gagal: %v %v", ids, err)
	}
	// bentuk data biasa
	if ids, err := parseModelIDs([]byte(`{"data":[{"id":"z"}]}`)); err != nil || len(ids) != 1 || ids[0] != "z" {
		t.Fatalf("parse data gagal: %v %v", ids, err)
	}
}
