package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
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

func TestParseArgs(t *testing.T) {
	cases := []struct {
		in      string
		wantErr bool
		path    string
	}{
		{`{"path":"a.txt"}`, false, "a.txt"},
		{`{"path":`, true, ""},
		{``, false, ""},
		{`"{\"path\":\"b.txt\"}"`, false, "b.txt"},
	}
	for _, c := range cases {
		got, err := parseArgs(c.in)
		if (err != nil) != c.wantErr {
			t.Fatalf("parseArgs(%q) err=%v wantErr=%v", c.in, err, c.wantErr)
		}
		if err == nil && c.path != "" && got["path"] != c.path {
			t.Fatalf("parseArgs(%q) path=%v want %q", c.in, got["path"], c.path)
		}
	}
}

func TestTruncateUTF8(t *testing.T) {
	s := strings.Repeat("é", 100) // 2 byte per rune
	out := truncate(s, 7)
	for i := 0; i < len(out); i++ {
		if out[i] == 0xc3 && i+1 < len(out) && out[i+1]&0xc0 != 0x80 {
			t.Fatalf("byte UTF-8 rusak di posisi %d: %q", i, out)
		}
	}
	if !strings.HasPrefix(out, "ééé") {
		t.Fatalf("prefix hilang: %q", out)
	}
}

func TestResolvePathSandbox(t *testing.T) {
	ws := t.TempDir()
	old, _ := os.Getwd()
	if err := os.Chdir(ws); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(old)

	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(ws, "link")); err != nil {
		t.Fatal(err)
	}

	if _, err := resolvePath("ok.txt"); err != nil {
		t.Fatalf("path dalam workspace ditolak: %v", err)
	}
	if _, err := resolvePath("../etc/passwd"); err == nil {
		t.Fatal("path ../../ harus ditolak")
	}
	if _, err := resolvePath("~/x"); err == nil {
		t.Fatal("path ~ harus ditolak di mode workspace")
	}
	if _, err := resolvePath("link/newdir/file.txt"); err == nil {
		t.Fatal("symlink keluar workspace harus ditolak")
	}
	if _, err := resolvePath("/etc/passwd"); err == nil {
		t.Fatal("path absolut luar harus ditolak")
	}
	// file yang sudah ada lewat symlink juga ditolak
	os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("x"), 0o644)
	if _, err := resolvePath("link/secret.txt"); err == nil {
		t.Fatal("baca lewat symlink keluar harus ditolak")
	}
}

func TestResolvePathFullAccess(t *testing.T) {
	ws := t.TempDir()
	old, _ := os.Getwd()
	os.Chdir(ws)
	defer os.Chdir(old)
	setFullAccess(true)
	defer setFullAccess(false)
	if _, err := resolvePath("/etc/hostname"); err != nil {
		t.Fatalf("full access harus mengizinkan path absolut luar: %v", err)
	}
}

func TestIsPrivateIPDocumentationPrefix(t *testing.T) {
	if !isPrivateIP(net.ParseIP("3fff::1")) {
		t.Fatal("3fff::/20 dokumentasi harus diblokir")
	}
}

func TestValidateBaseURL(t *testing.T) {
	bad := []string{"", "ftp://x", "http://127.0.0.1.evil.com/v1", "http://localhost.evil.com", "http://example.com", "https://user:pw@api.cfrouter.com/v1"}
	for _, u := range bad {
		if err := validateBaseURL(u); err == nil {
			t.Errorf("validateBaseURL(%q) harus error", u)
		}
	}
	good := []string{"https://api.cfrouter.com/v1", "https://api.cfrouter.my.id/v1", "HTTPS://API.CFROUTER.COM/v1", "http://127.0.0.1:8717/v1", "http://localhost:8080/v1", "http://[::1]:9000/v1"}
	for _, u := range good {
		if err := validateBaseURL(u); err != nil {
			t.Errorf("validateBaseURL(%q) harus valid: %v", u, err)
		}
	}
}

func TestIsPrivateIP(t *testing.T) {
	private := []string{"127.0.0.1", "0.0.0.0", "0.0.0.1", "10.1.2.3", "192.168.1.1", "172.16.0.1", "169.254.169.254", "100.64.0.1", "::1", "fe80::1", "fd00::1", "::ffff:127.0.0.1", "198.18.0.1", "240.0.0.1",
		// IPv6 yang menyematkan IPv4 (kandidat bypass SSRF lewat NAT64/6to4/IPv4-compatible)
		"::127.0.0.1", "::ffff:0:127.0.0.1", "64:ff9b::127.0.0.1", "64:ff9b::169.254.169.254", "64:ff9b:1::127.0.0.1", "2002:7f00:1::1", "2002:a9fe:a9fe::1"}
	for _, s := range private {
		ip := parseIPForTest(s)
		if !isPrivateIP(ip) {
			t.Errorf("isPrivateIP(%s) harus true", s)
		}
	}
	public := []string{"8.8.8.8", "1.1.1.1", "104.16.0.1", "2606:4700:4700::1111", "2001:4860:4860::8888"}
	for _, s := range public {
		ip := parseIPForTest(s)
		if isPrivateIP(ip) {
			t.Errorf("isPrivateIP(%s) harus false", s)
		}
	}
}

func TestSetActiveSecretsConcurrent(t *testing.T) {
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			setActiveSecrets(fmt.Sprintf("concurrent-secret-%02d-xxxx", i))
			_ = secretValues()
		}(i)
	}
	wg.Wait()
	vals := secretValues()
	got := 0
	for _, v := range vals {
		if strings.HasPrefix(v, "concurrent-secret-") {
			got++
		}
	}
	if got != 64 {
		t.Fatalf("rahasia hilang: %d/64", got)
	}
}

func TestSSEIndexReuseContinuation(t *testing.T) {
	res := chatResult{}
	calls := map[int]*ToolCall{}
	order := []int{}
	lastIdx := -1
	handleSSEPayload(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"read_file","arguments":"{\"path\":"}}]},"finish_reason":null}]}`, &res, calls, &order, &lastIdx, nil)
	handleSSEPayload(`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"a.txt\"}"}}]},"finish_reason":null}]}`, &res, calls, &order, &lastIdx, nil)
	handleSSEPayload(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_b","type":"function","function":{"name":"list_dir","arguments":"{\"path\":"}}]},"finish_reason":null}]}`, &res, calls, &order, &lastIdx, nil)
	handleSSEPayload(`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\".\"}"}}]},"finish_reason":null}]}`, &res, calls, &order, &lastIdx, nil)
	for _, i := range order {
		res.ToolCalls = append(res.ToolCalls, *calls[i])
	}
	if len(res.ToolCalls) != 2 {
		t.Fatalf("harus 2 tool call, dapat %d", len(res.ToolCalls))
	}
	if res.ToolCalls[0].Function.Arguments != `{"path":"a.txt"}` || res.ToolCalls[1].Function.Arguments != `{"path":"."}` {
		t.Fatalf("args tercampur: %q | %q", res.ToolCalls[0].Function.Arguments, res.ToolCalls[1].Function.Arguments)
	}
}

func TestSSEToolCallIndexReuseNewID(t *testing.T) {
	res := chatResult{}
	calls := map[int]*ToolCall{}
	order := []int{}
	lastIdx := -1
	handleSSEPayload(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a.txt\"}"}}]},"finish_reason":null}]}`, &res, calls, &order, &lastIdx, nil)
	handleSSEPayload(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_b","type":"function","function":{"name":"list_dir","arguments":"{}"}}]},"finish_reason":null}]}`, &res, calls, &order, &lastIdx, nil)
	for _, i := range order {
		res.ToolCalls = append(res.ToolCalls, *calls[i])
	}
	if len(res.ToolCalls) != 2 {
		t.Fatalf("harus 2 tool call terpisah, dapat %d: %+v", len(res.ToolCalls), res.ToolCalls)
	}
	if res.ToolCalls[0].Function.Name != "read_file" || res.ToolCalls[1].Function.Name != "list_dir" {
		t.Fatalf("nama tercampur: %+v", res.ToolCalls)
	}
}

func TestSSEToolCallArgumentsObject(t *testing.T) {
	res := chatResult{}
	calls := map[int]*ToolCall{}
	order := []int{}
	lastIdx := -1
	handleSSEPayload(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"write_file","arguments":{"path":"x","content":"y"}}}]},"finish_reason":null}]}`, &res, calls, &order, &lastIdx, nil)
	if len(order) != 1 {
		t.Fatalf("tool call dengan arguments object harus terbaca, dapat %d", len(order))
	}
	got := calls[order[0]].Function.Arguments
	if !strings.Contains(got, `"path":"x"`) {
		t.Fatalf("arguments object tidak dikonversi: %q", got)
	}
}

func TestActiveSecretsConcurrentNoLoss(t *testing.T) {
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			setActiveSecrets(fmt.Sprintf("race-secret-%02d-xxxxxxxx", i))
			_ = secretValues()
		}(i)
	}
	wg.Wait()
	got := 0
	for _, v := range secretValues() {
		if strings.HasPrefix(v, "race-secret-") {
			got++
		}
	}
	if got != 64 {
		t.Fatalf("update hilang: %d/64", got)
	}
}

func TestUsageCacheFields(t *testing.T) {
	var u Usage
	raw := `{"prompt_tokens":1200,"completion_tokens":60,"total_tokens":1260,"prompt_tokens_details":{"cached_tokens":900}}`
	if err := json.Unmarshal([]byte(raw), &u); err != nil {
		t.Fatal(err)
	}
	if u.Prompt() != 1200 || u.Output() != 60 || u.Total() != 1260 || u.CacheRead() != 900 {
		t.Fatalf("usage parse salah: prompt=%d out=%d total=%d cache=%d", u.Prompt(), u.Output(), u.Total(), u.CacheRead())
	}
	var u2 Usage
	raw2 := `{"input_tokens":100,"output_tokens":20,"cache_read_input_tokens":70}`
	if err := json.Unmarshal([]byte(raw2), &u2); err != nil {
		t.Fatal(err)
	}
	if u2.Prompt() != 170 || u2.Output() != 20 || u2.Total() != 190 || u2.CacheRead() != 70 {
		t.Fatalf("usage alternatif salah: %+v", u2)
	}
	var u3 Usage
	raw3 := `{"input_tokens":100,"output_tokens":20,"input_tokens_details":{"cached_tokens":70,"cache_write_tokens":5}}`
	if err := json.Unmarshal([]byte(raw3), &u3); err != nil {
		t.Fatal(err)
	}
	if u3.Prompt() != 100 || u3.CacheRead() != 70 || u3.CacheWrite() != 5 {
		t.Fatalf("Responses usage salah: %+v", u3)
	}
	var u4 Usage
	raw4 := `{"input_tokens":100,"output_tokens":20,"cache_read_input_tokens":900,"cache_creation_input_tokens":100}`
	if err := json.Unmarshal([]byte(raw4), &u4); err != nil {
		t.Fatal(err)
	}
	if u4.Prompt() != 1100 || u4.CacheRead() != 900 || u4.CacheWrite() != 100 {
		t.Fatalf("usage format alternatif salah: %+v", u4)
	}
	if u2.CacheWrite() != 0 {
		t.Fatalf("cache write harus 0, dapat %d", u2.CacheWrite())
	}
}

func TestContextEventBreakdown(t *testing.T) {
	msgs := []Message{{Role: "system", Content: strings.Repeat("s", 400)}, {Role: "user", Content: strings.Repeat("u", 400)}}
	ev := contextEvent(msgs, defaultConfig())
	tools := toolSchemaTokens()
	if tools <= 0 {
		t.Fatalf("perkiraan token skema tool harus > 0: %v", ev)
	}
	if ev["tokens"].(int) != estimateTokens(msgs)+tools {
		t.Fatalf("tokens harus pesan+tools: %v (tools %d)", ev, tools)
	}
	if ev["tools"].(int) != tools {
		t.Fatalf("tools harus %d, dapat %v", tools, ev["tools"])
	}
	if ev["system"].(int) != 100 {
		t.Fatalf("system harus 100, dapat %v", ev["system"])
	}
	if ev["messages"].(int) != 2 || ev["limit"].(int) != defaultContextLimit {
		t.Fatalf("field context salah: %v", ev)
	}
	chat := ev["chat"].(int)
	if chat < 90 || chat > 110 {
		t.Fatalf("chat harus ~100 (tidak boleh dimakan tools), dapat %d", chat)
	}
	if ev["system"].(int)+ev["tools"].(int)+chat != ev["tokens"].(int) {
		t.Fatalf("system+tools+chat harus == tokens: %v", ev)
	}
}

// Nilai config yang datang dari env overlay tidak boleh ikut tersimpan ke
// config.json saat user menyimpan pengaturan dari Web UI; perubahan eksplisit
// user tetap disimpan.
func TestWebConfigPersistenceFailureDoesNotCommitRuntime(t *testing.T) {
	setFullAccess(false)
	initial := defaultConfig()
	initial.Model = "before"
	s := &webServer{cfg: initial, approveAlways: true}
	candidate := initial
	candidate.Model = "after"
	candidate.FullAccess = true
	wantErr := fmt.Errorf("disk full")
	err := s.commitConfig(candidate, candidate, true, func(Config) error {
		return wantErr
	})
	if err != wantErr {
		t.Fatalf("commit error = %v; want %v", err, wantErr)
	}
	s.mu.Lock()
	gotCfg := s.cfg
	gotApproveAlways := s.approveAlways
	s.mu.Unlock()
	if gotCfg != initial {
		t.Fatalf("runtime config changed after persistence failure: got %+v want %+v", gotCfg, initial)
	}
	if !gotApproveAlways {
		t.Fatal("session approval state changed after persistence failure")
	}
	if fullAccessEnabled() {
		t.Fatal("global full-access state changed after persistence failure")
	}
}

func TestWebConfigSaveIgnoresEnvOverlay(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CFCODE_MODEL", "ENV-MODEL")
	t.Setenv("CFROUTER_BASE_URL", "https://env.example.com/v1")
	defer setFullAccess(false) // handler POST /api/config men-set global fullAccess
	if err := saveConfig(Config{BaseURL: "https://file.example.com/v1", APIKey: "sk-file1234567890", Model: "file-model", MaxTurns: 40}); err != nil {
		t.Fatal(err)
	}
	s := &webServer{cfg: loadConfig(), token: "tok_test_1234567890", allowedHosts: map[string]bool{"127.0.0.1:8717": true}, pending: map[string]*pendingApproval{}}
	if s.cfg.Model != "ENV-MODEL" || s.cfg.BaseURL != "https://env.example.com/v1" {
		t.Fatalf("overlay env tidak aktif: %+v", s.cfg)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/config", s.handleConfig)
	h := s.securityMiddleware(mux)

	// Simpan pengaturan seperti Web UI: kirim ulang nilai yang tampil (dari env) + ubah full_access.
	w := reqWeb(h, "POST", "/api/config", `{"model":"ENV-MODEL","base_url":"https://env.example.com/v1","full_access":true}`)
	if w.Code != 200 {
		t.Fatalf("save: code=%d body=%s", w.Code, w.Body.String())
	}
	fc, err := loadFileConfig()
	if err != nil {
		t.Fatal(err)
	}
	if fc.Model != "file-model" || fc.BaseURL != "https://file.example.com/v1" {
		t.Fatalf("nilai env ikut tersimpan ke file: %+v", fc)
	}
	if !fc.FullAccess {
		t.Fatalf("perubahan eksplisit full_access tidak tersimpan: %+v", fc)
	}
	// Perubahan model eksplisit tetap tersimpan.
	if w := reqWeb(h, "POST", "/api/config", `{"model":"pilihan-user","auto_approve":true}`); w.Code != 200 {
		t.Fatalf("save model: code=%d body=%s", w.Code, w.Body.String())
	}
	fc, _ = loadFileConfig()
	if fc.Model != "pilihan-user" || !fc.AutoApprove {
		t.Fatalf("perubahan user tidak tersimpan: %+v", fc)
	}
}

// Mematikan auto_approve / full_access dari Web UI harus tersimpan ke config.json.
func TestWebConfigSaveDisableAutoApproveAndFullAccess(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CFCODE_AUTO_APPROVE", "")
	t.Setenv("CFCODE_FULL_ACCESS", "")
	if err := saveConfig(Config{BaseURL: "https://api.cfrouter.com/v1", Model: "m", MaxTurns: 40, AutoApprove: true, FullAccess: true}); err != nil {
		t.Fatal(err)
	}
	s := &webServer{cfg: loadConfig(), token: "tok_test_1234567890", allowedHosts: map[string]bool{"127.0.0.1:8717": true}, pending: map[string]*pendingApproval{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/config", s.handleConfig)
	h := s.securityMiddleware(mux)

	w := reqWeb(h, "POST", "/api/config", `{"auto_approve":false,"full_access":false}`)
	if w.Code != 200 {
		t.Fatalf("save: code=%d body=%s", w.Code, w.Body.String())
	}
	var cfgResp struct {
		AutoApprove bool `json:"auto_approve"`
		FullAccess  bool `json:"full_access"`
	}
	json.Unmarshal(reqWeb(h, "GET", "/api/config", "").Body.Bytes(), &cfgResp)
	if cfgResp.AutoApprove || cfgResp.FullAccess {
		t.Fatalf("runtime masih aktif: %+v", cfgResp)
	}
	fc, err := loadFileConfig()
	if err != nil {
		t.Fatal(err)
	}
	if fc.AutoApprove || fc.FullAccess {
		t.Fatalf("nilai false tidak tersimpan ke config.json: %+v", fc)
	}

	// Kalau env CFCODE_AUTO_APPROVE=1 aktif, nilai yang sama dengan env tidak ditulis.
	t.Setenv("CFCODE_AUTO_APPROVE", "1")
	if w := reqWeb(h, "POST", "/api/config", `{"auto_approve":true}`); w.Code != 200 {
		t.Fatalf("save env: code=%d body=%s", w.Code, w.Body.String())
	}
	fc, _ = loadFileConfig()
	if fc.AutoApprove {
		t.Fatalf("nilai dari env ikut tersimpan: %+v", fc)
	}
}

func TestLegacyBuiltinPluginRemoved(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root, err := userConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	pluginRoot := filepath.Join(root, "plugins")
	review := filepath.Join(pluginRoot, "review")
	if err := os.MkdirAll(review, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(review, "plugin.json"), []byte(legacyBuiltinManifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(review, "review-style.md"), []byte(legacyBuiltinStyle), 0o600); err != nil {
		t.Fatal(err)
	}
	removeLegacyBuiltinPlugins()
	if _, err := os.Stat(filepath.Join(review, "plugin.json")); !os.IsNotExist(err) {
		t.Fatalf("plugin contoh lama harus dihapus: %v", err)
	}
	// Plugin yang sudah diubah user tidak boleh dihapus.
	if err := os.MkdirAll(review, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(review, "plugin.json"), []byte(`{"name":"review","commands":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	removeLegacyBuiltinPlugins()
	if _, err := os.Stat(filepath.Join(review, "plugin.json")); err != nil {
		t.Fatalf("plugin yang diubah user tidak boleh dihapus: %v", err)
	}
}

func TestRedactSecrets(t *testing.T) {
	os.Setenv("CFROUTER_API_KEY", "sk-testkey-abcdef123456")
	defer os.Unsetenv("CFROUTER_API_KEY")
	in := "key sk-testkey-abcdef123456 dan Bearer abcdef.token-123"
	out := redactSecrets(in)
	if strings.Contains(out, "sk-testkey-abcdef123456") || strings.Contains(out, "abcdef.token-123") {
		t.Fatalf("rahasia tidak diredaksi: %q", out)
	}
}

func TestSanitizeToolName(t *testing.T) {
	cases := map[string]string{"My Plugin!": "my-plugin", "!!!": "unnamed", "a_b-c": "a_b-c", "A.B": "a-b"}
	for in, want := range cases {
		if got := sanitizeToolName(in); got != want {
			t.Errorf("sanitizeToolName(%q)=%q want %q", in, got, want)
		}
	}
}

func TestSaveSessionDoesNotMutateHistory(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	msgs := []Message{
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "1", Function: ToolFunction{Name: "run_command", Arguments: `{"command":"export K=sk-abcdef123456"}`}}}},
	}
	orig := msgs[0].ToolCalls[0].Function.Arguments
	if _, err := saveSession("", msgs); err != nil {
		t.Fatal(err)
	}
	if msgs[0].ToolCalls[0].Function.Arguments != orig {
		t.Fatalf("riwayat hidup ikut berubah: %q", msgs[0].ToolCalls[0].Function.Arguments)
	}
}

func TestLimitedBufferTruncatedFlag(t *testing.T) {
	l := &limitedBuffer{max: 4}
	l.Write([]byte("abcd"))
	if l.Truncated() {
		t.Fatal("tepat di batas bukan truncated")
	}
	l.Write([]byte("e"))
	if !l.Truncated() {
		t.Fatal("kelebihan harus truncated")
	}
	if l.String() != "abcd" {
		t.Fatalf("isi: %q", l.String())
	}
}

// ---- SSE assembly via server nyata ----

func sseServer(t *testing.T, frames []string, done bool) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"data":[{"id":"m1"},{"id":"m2"}]}`)
			return
		case "/v1/chat/completions":
			w.Header().Set("Content-Type", "text/event-stream")
			for _, f := range frames {
				fmt.Fprintf(w, "data: %s\n\n", f)
			}
			if done {
				fmt.Fprint(w, "data: [DONE]\n\n")
			}
			return
		}
		http.NotFound(w, r)
	}))
}

func testCfg(base string) Config {
	c := defaultConfig()
	c.BaseURL = base + "/v1"
	c.APIKey = "sk-test"
	c.Model = "m1"
	return c
}

func TestChatStreamParallelToolCallsWithoutIndex(t *testing.T) {
	frames := []string{
		`{"choices":[{"delta":{"tool_calls":[{"id":"call_a","type":"function","function":{"name":"read_file","arguments":"{\"path\":"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"function":{"arguments":"\"a.txt\"}"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"id":"call_b","type":"function","function":{"name":"list_dir","arguments":"{}"}}]}}]}`,
		`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
	}
	srv := sseServer(t, frames, true)
	defer srv.Close()
	res, err := chatStream(context.Background(), testCfg(srv.URL), []Message{{Role: "user", Content: "x"}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.ToolCalls) != 2 {
		t.Fatalf("tool calls=%d want 2: %+v", len(res.ToolCalls), res.ToolCalls)
	}
	if res.ToolCalls[0].Function.Name != "read_file" || res.ToolCalls[0].Function.Arguments != `{"path":"a.txt"}` {
		t.Fatalf("call 0: %+v", res.ToolCalls[0])
	}
	if res.ToolCalls[1].Function.Name != "list_dir" {
		t.Fatalf("call 1: %+v", res.ToolCalls[1])
	}
}

func TestChatStreamTruncatedMarker(t *testing.T) {
	frames := []string{`{"choices":[{"delta":{"content":"halo"}}]}`}
	srv := sseServer(t, frames, false)
	defer srv.Close()
	res, err := chatStream(context.Background(), testCfg(srv.URL), []Message{{Role: "user", Content: "x"}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Truncated {
		t.Fatalf("harus ditandai truncated: %+v", res)
	}
}

func TestChatStreamRetry429(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(429)
			io.WriteString(w, `{"error":"rate limit"}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	res, err := chatStream(context.Background(), testCfg(srv.URL), []Message{{Role: "user", Content: "x"}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Content != "ok" || calls != 2 {
		t.Fatalf("content=%q calls=%d", res.Content, calls)
	}
}

func TestChatStreamNonRetryable400(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		io.WriteString(w, `{"error":"bad"}`)
	}))
	defer srv.Close()
	_, err := chatStream(context.Background(), testCfg(srv.URL), []Message{{Role: "user", Content: "x"}}, nil, nil)
	if err == nil {
		t.Fatal("400 harus error")
	}
}

func TestChatStreamDoesNotFollowRedirect(t *testing.T) {
	var targetCalls atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetCalls.Add(1)
		if got := r.Header.Get("Authorization"); got != "" {
			t.Errorf("redirect target received Authorization header %q", got)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"unexpected\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer target.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/v1/chat/completions", http.StatusFound)
	}))
	defer origin.Close()
	_, err := chatStream(context.Background(), testCfg(origin.URL), []Message{{Role: "user", Content: "x"}}, nil, nil)
	if err == nil {
		t.Fatal("redirect response must not be treated as an upstream completion")
	}
	if got := targetCalls.Load(); got != 0 {
		t.Fatalf("redirect target was contacted %d times", got)
	}
}

func TestChatStreamCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	go func() { cancel() }()
	_, err := chatStream(ctx, testCfg(srv.URL), []Message{{Role: "user", Content: "x"}}, nil, nil)
	if err == nil {
		t.Fatal("harus error saat cancel")
	}
}

func TestListModels(t *testing.T) {
	srv := sseServer(t, nil, false)
	defer srv.Close()
	ids, err := listModels(testCfg(srv.URL))
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 || ids[0] != "m1" {
		t.Fatalf("ids=%v", ids)
	}
}

func TestPluginManifestParse(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	pdir := filepath.Join(dir, ".cfcode", "plugins", "demo")
	os.MkdirAll(pdir, 0o700)
	os.WriteFile(filepath.Join(pdir, "plugin.json"), []byte(`{"name":"demo","commands":[{"name":"halo","prompt":"sapa"}],"skills":[{"name":"gaya","file":"gaya.md"}],"tools":[{"name":"cek","script":"cek.sh"}]}`), 0o600)
	os.WriteFile(filepath.Join(pdir, "gaya.md"), []byte("gaya khusus"), 0o600)
	os.WriteFile(filepath.Join(pdir, "cek.sh"), []byte("#!/bin/sh\necho cek \"$1\"\n"), 0o700)
	list, err := reloadPlugins()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Manifest.Name != "demo" {
		t.Fatalf("list=%+v", list)
	}
	if !strings.Contains(pluginPromptBlock(), "gaya khusus") {
		t.Fatal("skill tidak masuk prompt")
	}
	if _, ok := pluginCommands()["halo"]; !ok {
		t.Fatal("command tidak terdaftar")
	}
	tools := pluginToolSpecs()
	if len(tools) != 1 || tools[0].name != "plugin_demo_cek" {
		t.Fatalf("tools=%+v", tools)
	}
	out := execTool(tools[0].name, map[string]any{"input": "abc"})
	if !strings.Contains(out, "cek") {
		t.Fatalf("output plugin: %q", out)
	}
}

func TestPluginDuplicateToolNames(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	mk := func(folder, name, tool string) {
		p := filepath.Join(dir, ".cfcode", "plugins", folder)
		os.MkdirAll(p, 0o700)
		os.WriteFile(filepath.Join(p, "plugin.json"), []byte(fmt.Sprintf(`{"name":%q,"tools":[{"name":%q,"script":"x.sh"}]}`, name, tool)), 0o600)
		os.WriteFile(filepath.Join(p, "x.sh"), []byte("#!/bin/sh\necho x\n"), 0o700)
	}
	mk("a", "a", "b_c")
	mk("a_b", "a_b", "c")
	reloadPlugins()
	tools := pluginToolSpecs()
	seen := map[string]int{}
	for _, tl := range tools {
		seen[tl.name]++
	}
	for n, c := range seen {
		if c > 1 {
			t.Fatalf("tool %s duplikat", n)
		}
	}
}

func TestIdleBodyClosesOnStall(t *testing.T) {
	pr, pw := io.Pipe()
	ib := newIdleBody(pr, 150*time.Millisecond)
	defer ib.Close()
	start := time.Now()
	_, err := ib.Read(make([]byte, 8))
	if err == nil {
		t.Fatal("harus error karena idle")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("terlalu lama: %v", time.Since(start))
	}
	pw.Close()
}

func parseIPForTest(s string) net.IP {
	return net.ParseIP(s)
}

// max_turns & context_limit bisa diatur dari Web UI (/api/config), tersimpan ke config.json.
func TestWebConfigSaveMaxTurnsAndContextLimit(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s := &webServer{cfg: loadConfig(), token: "tok_test_1234567890", allowedHosts: map[string]bool{"127.0.0.1:8717": true}, pending: map[string]*pendingApproval{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/config", s.handleConfig)
	h := s.securityMiddleware(mux)

	// GET awal: default 200 turn, context_limit 100000.
	w := reqWeb(h, "GET", "/api/config", "")
	if w.Code != 200 {
		t.Fatalf("GET: code=%d body=%s", w.Code, w.Body.String())
	}
	var cfgResp struct {
		MaxTurns     int `json:"max_turns"`
		ContextLimit int `json:"context_limit"`
	}
	json.Unmarshal(w.Body.Bytes(), &cfgResp)
	if cfgResp.MaxTurns != defaultMaxTurns || cfgResp.ContextLimit != defaultContextLimit {
		t.Fatalf("default salah: %+v", cfgResp)
	}

	// Simpan nilai baru.
	w = reqWeb(h, "POST", "/api/config", `{"max_turns":500,"context_limit":250000}`)
	if w.Code != 200 {
		t.Fatalf("POST: code=%d body=%s", w.Code, w.Body.String())
	}
	json.Unmarshal(reqWeb(h, "GET", "/api/config", "").Body.Bytes(), &cfgResp)
	if cfgResp.MaxTurns != 500 || cfgResp.ContextLimit != 250000 {
		t.Fatalf("runtime tidak berubah: %+v", cfgResp)
	}
	fc, err := loadFileConfig()
	if err != nil {
		t.Fatal(err)
	}
	if fc.MaxTurns != 500 || fc.ContextLimit != 250000 {
		t.Fatalf("tidak tersimpan ke config.json: %+v", fc)
	}
	// Nilai baru dipakai compaction: contextEvent memakai limit baru.
	if cfgLimit := configContextLimit(fc); cfgLimit != 250000 {
		t.Fatalf("configContextLimit=%d", cfgLimit)
	}

	// Validasi rentang.
	for _, bad := range []string{`{"max_turns":0}`, `{"max_turns":1001}`, `{"context_limit":999}`, `{"context_limit":10000001}`} {
		if w := reqWeb(h, "POST", "/api/config", bad); w.Code != 400 {
			t.Fatalf("%s harus 400, dapat %d", bad, w.Code)
		}
	}

	// Clamp normalizeConfig untuk file manual.
	cfg := normalizeConfig(Config{MaxTurns: 5000})
	if cfg.MaxTurns != maxTurnsLimit {
		t.Fatalf("clamp gagal: %d", cfg.MaxTurns)
	}
}

var _ = json.Valid
