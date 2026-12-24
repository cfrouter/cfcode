package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestMain juga melayani mode "fake MCP server" (dipanggil ulang oleh test
// sebagai child process) supaya test tidak butuh Python/Node.
func TestMain(m *testing.M) {
	if os.Getenv("CFCODE_FAKE_MCP") == "1" {
		runFakeMCP()
		return
	}
	os.Exit(m.Run())
}

func runFakeMCP() {
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 1024), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var req struct {
			ID     *int            `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal([]byte(line), &req) != nil {
			continue
		}
		if req.ID == nil {
			continue // notification
		}
		var result any
		switch req.Method {
		case "initialize":
			result = map[string]any{
				"protocolVersion": "2024-11-05",
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "fake", "version": "1.0.0"},
			}
		case "tools/list":
			result = map[string]any{"tools": []map[string]any{{
				"name":        "echo",
				"description": "Echo text",
				"inputSchema": map[string]any{
					"type":       "object",
					"properties": map[string]any{"text": map[string]any{"type": "string"}},
					"required":   []string{"text"},
				},
			}}}
		case "tools/call":
			var p struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			}
			_ = json.Unmarshal(req.Params, &p)
			txt, _ := p.Arguments["text"].(string)
			result = map[string]any{"content": []map[string]any{{"type": "text", "text": "ECHO: " + txt}}}
		default:
			resp, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": *req.ID, "error": map[string]any{"code": -32601, "message": "method tidak dikenal"}})
			fmt.Println(string(resp))
			continue
		}
		resp, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": *req.ID, "result": result})
		fmt.Println(string(resp))
	}
}

func writeFakeMCPConnectors(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CFCODE_FAKE_MCP", "1")
	cc := connectorsConfig{MCP: mcpConnector{Servers: []mcpServerConfig{{
		Name: "fake", Command: exe, Enabled: true,
	}}}}
	if err := saveConnectors(cc); err != nil {
		t.Fatal(err)
	}
	resetMCPCache()
	t.Cleanup(resetMCPCache)
}

func TestMCPListAndCall(t *testing.T) {
	writeFakeMCPConnectors(t)
	servers := enabledMCPServers()
	if len(servers) != 1 {
		t.Fatalf("server MCP tidak terbaca: %+v", servers)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15_000_000_000)
	defer cancel()
	defs, err := mcpListTools(ctx, servers[0])
	if err != nil {
		t.Fatalf("tools/list gagal: %v", err)
	}
	if len(defs) != 1 || defs[0].Name != "echo" {
		t.Fatalf("tools salah: %+v", defs)
	}
	out, err := mcpCallTool(ctx, servers[0], "echo", map[string]any{"text": "halo"})
	if err != nil {
		t.Fatalf("tools/call gagal: %v", err)
	}
	if out != "ECHO: halo" {
		t.Fatalf("output salah: %q", out)
	}
}

func TestMCPToolsIntegratedIntoAgent(t *testing.T) {
	writeFakeMCPConnectors(t)
	// Refresh sinkron supaya cache terisi.
	if err := refreshMCPToolsForCurrent(); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, sp := range allTools() {
		if sp.name == "mcp_fake_echo" {
			found = true
			if sp.readOnly {
				t.Fatal("tool MCP harus butuh approval (readOnly=false)")
			}
		}
	}
	if !found {
		t.Fatalf("tool mcp_fake_echo tidak muncul di allTools")
	}
	out := execToolCtx(context.Background(), "mcp_fake_echo", map[string]any{"text": "dunia"})
	if out != "ECHO: dunia" {
		t.Fatalf("execToolCtx MCP salah: %q", out)
	}
	// Pastikan command tidak dikenal tetap error biasa.
	if got := execToolCtx(context.Background(), "mcp_tidakada_x", nil); !strings.HasPrefix(got, "error: tool tidak dikenal") {
		t.Fatalf("tool mcp asing harus error: %q", got)
	}
	_ = exec.Command
}

func fakeChatUpstream(t *testing.T, text string) *httptest.Server {
	t.Helper()
	frames := []string{
		fmt.Sprintf(`{"choices":[{"delta":{"content":%q},"finish_reason":null}]}`, text),
		`{"choices":[{"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`,
	}
	return sseFramesServer(t, frames)
}

func TestConnectorsSaveLoadAndMask(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cc, err := loadConnectors()
	if err != nil {
		t.Fatal(err)
	}
	if cc.Telegram.Enabled || cc.Discord.Enabled {
		t.Fatal("default harus disabled")
	}
	cc.Telegram = telegramConnector{Enabled: true, Token: "123456:ABC-DEF-token", AllowChatIDs: "1,2"}
	cc.Discord = discordConnector{Enabled: true, Token: "discord-token-xyz", ChannelID: "42"}
	if err := saveConnectors(cc); err != nil {
		t.Fatal(err)
	}
	p, _ := connectorsPath()
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm()&0o077 != 0 {
		t.Fatalf("connectors.json izin terlalu luas: %o", fi.Mode().Perm())
	}
	got, err := loadConnectors()
	if err != nil {
		t.Fatal(err)
	}
	if got.Telegram.Token != "123456:ABC-DEF-token" || got.Discord.ChannelID != "42" {
		t.Fatalf("roundtrip salah: %+v", got)
	}
	m := maskConnectorToken("123456:ABC-DEF-token")
	if strings.Contains(m, "ABC-DEF") {
		t.Fatalf("token mask bocor: %s", m)
	}
}

func TestConnectorsHandlerSaveKeepsTokenWhenEmpty(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CFCODE_TELEGRAM_API", "http://127.0.0.1:1")
	t.Cleanup(stopConnectorBridges)
	s := &webServer{cfg: defaultConfig(), token: "tok_test_1234567890", allowedHosts: map[string]bool{"127.0.0.1:8717": true}, pending: map[string]*pendingApproval{}}
	cc := connectorsConfig{}
	cc.Telegram.Token = "123456:ABC-DEF-token"
	cc.Telegram.Enabled = true
	if err := saveConnectors(cc); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/connectors", s.handleConnectors)
	h := s.securityMiddleware(mux)

	// GET: token termask, bukan raw.
	w := reqWeb(h, "GET", "/api/connectors", "")
	if w.Code != 200 || strings.Contains(w.Body.String(), "ABC-DEF") {
		t.Fatalf("GET bocor/salah: %d %s", w.Code, w.Body.String())
	}
	// POST tanpa token → token lama dipertahankan, allow list berubah.
	w = reqWeb(h, "POST", "/api/connectors", `{"telegram":{"enabled":true,"allow_chat_ids":"10, 20"}}`)
	if w.Code != 200 {
		t.Fatalf("POST gagal: %d %s", w.Code, w.Body.String())
	}
	got, _ := loadConnectors()
	if got.Telegram.Token != "123456:ABC-DEF-token" || got.Telegram.AllowChatIDs != "10,20" {
		t.Fatalf("token hilang / allow salah: %+v", got.Telegram)
	}
	// clear_token menghapus.
	w = reqWeb(h, "POST", "/api/connectors", `{"telegram":{"clear_token":true}}`)
	if w.Code != 200 {
		t.Fatalf("clear gagal: %d", w.Code)
	}
	got, _ = loadConnectors()
	if got.Telegram.Token != "" {
		t.Fatalf("clear_token tidak menghapus: %+v", got.Telegram)
	}
}

func TestMarkdownToTelegramHTML(t *testing.T) {
	in := "## Judul\n**tebal** dan *miring* serta ~~coret~~ dan `kode <x>`\n[link](https://cfrouter.com/a)\n```go\nfmt.Println(\"<hai>\")\n```\nskrip <script>alert(1)</script>"
	out := markdownToTelegramHTML(in)
	for _, want := range []string{"<b>tebal</b>", "<i>miring</i>", "<s>coret</s>", "<code>kode &lt;x&gt;</code>",
		`<a href="https://cfrouter.com/a">link</a>`, `<pre><code class="language-go">fmt.Println(&#34;&lt;hai&gt;&#34;)</code></pre>`,
		"&lt;script&gt;alert(1)&lt;/script&gt;"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output tidak memuat %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "<script>") {
		t.Fatal("script tag tidak boleh lolos mentah")
	}
	// placeholders harus habis dikembalikan (tidak ada \uE000 tersisa)
	if strings.Contains(out, "\uE000") {
		t.Fatalf("placeholder tersisa: %q", out)
	}
}

func TestTelegramBridgeRepliesAllowedOnly(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	// Fake LLM upstream.
	up := fakeChatUpstream(t, "Halo dari bot")
	// Fake Telegram API.
	var mu sync.Mutex
	sent := map[int64]string{}
	polled := int32(0)
	tele := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/getUpdates"):
			n := atomic.AddInt32(&polled, 1)
			w.Header().Set("Content-Type", "application/json")
			if n == 1 {
				_, _ = w.Write([]byte(`{"ok":true,"result":[{"update_id":1,"message":{"text":"halo bot","chat":{"id":111}}},{"update_id":2,"message":{"text":"dari orang asing","chat":{"id":999}}}]}`))
				return
			}
			time.Sleep(150 * time.Millisecond)
			_, _ = w.Write([]byte(`{"ok":true,"result":[]}`))
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			var body struct {
				ChatID int64  `json:"chat_id"`
				Text   string `json:"text"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			sent[body.ChatID] = body.Text
			mu.Unlock()
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer tele.Close()
	t.Setenv("CFCODE_TELEGRAM_API", tele.URL)

	s := &webServer{cfg: defaultConfig(), token: "tok_test_1234567890", allowedHosts: map[string]bool{"127.0.0.1:8717": true}, pending: map[string]*pendingApproval{}}
	s.cfg.BaseURL = up.URL
	s.cfg.APIKey = "sk-test-1234567890abcdef"
	ctx, cancel := context.WithCancel(context.Background())
	go s.runTelegramBridge(ctx, telegramConnector{Enabled: true, Token: "123:ABC", AllowChatIDs: "111"})
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		_, ok111 := sent[111]
		_, ok999 := sent[999]
		mu.Unlock()
		if ok111 {
			if ok999 {
				t.Fatal("chat id 999 (tidak di allowlist) ikut dijawab")
			}
			cancel()
			mu.Lock()
			got := sent[111]
			mu.Unlock()
			if !strings.Contains(got, "Halo dari bot") {
				t.Fatalf("balasan salah: %q", got)
			}
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	cancel()
	t.Fatal("bot tidak membalas chat yang diizinkan dalam 10 detik")
}

func TestDiscordMessageAllowed(t *testing.T) {
	ch := parseConnectorIDs("100,200")
	us := parseConnectorIDs("7")
	if !discordMessageAllowed("100", "7", ch, us) {
		t.Fatal("channel+user cocok harus allowed")
	}
	if discordMessageAllowed("300", "7", ch, us) {
		t.Fatal("channel salah harus ditolak")
	}
	if discordMessageAllowed("100", "8", ch, us) {
		t.Fatal("user salah harus ditolak")
	}
	if discordMessageAllowed("100", "7", nil, nil) {
		t.Fatal("tanpa filter harus ditolak (default aman)")
	}
}

func TestConnectorChatClaimsAreAtomic(t *testing.T) {
	telegramState.mu.Lock()
	telegramState.running = map[int64]bool{}
	telegramState.mu.Unlock()
	discordState.mu.Lock()
	discordState.running = map[string]bool{}
	discordState.mu.Unlock()

	const contenders = 64
	start := make(chan struct{})
	var telegramWinners, discordWinners atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < contenders; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			if claimTelegramChat(555) {
				telegramWinners.Add(1)
			}
		}()
		go func() {
			defer wg.Done()
			<-start
			if claimDiscordChannel("channel-555") {
				discordWinners.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if got := telegramWinners.Load(); got != 1 {
		t.Fatalf("Telegram claims succeeded %d times; want 1", got)
	}
	if got := discordWinners.Load(); got != 1 {
		t.Fatalf("Discord claims succeeded %d times; want 1", got)
	}
	releaseTelegramChat(555)
	releaseDiscordChannel("channel-555")
	if !claimTelegramChat(555) || !claimDiscordChannel("channel-555") {
		t.Fatal("released chat/channel should be claimable again")
	}
	releaseTelegramChat(555)
	releaseDiscordChannel("channel-555")
}

func TestTelegramOffsetSavedAfterUpdateHandling(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	token := "123:offset-test"
	const chatID int64 = 987654321
	var pollCount atomic.Int32
	firstHandlingOffset := make(chan int64, 1)
	secondPollOffset := make(chan string, 1)
	tele := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/getUpdates"):
			if pollCount.Add(1) == 1 {
				_, _ = w.Write([]byte(fmt.Sprintf(`{"ok":true,"result":[{"update_id":7,"message":{"text":"halo","chat":{"id":%d}}}]}`, chatID)))
				return
			}
			select {
			case secondPollOffset <- r.URL.Query().Get("offset"):
			default:
			}
			_, _ = w.Write([]byte(`{"ok":true,"result":[]}`))
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			select {
			case firstHandlingOffset <- loadTelegramOffset(token):
			default:
			}
			_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":1}}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
		}
	}))
	defer tele.Close()
	t.Setenv("CFCODE_TELEGRAM_API", tele.URL)

	s := &webServer{cfg: defaultConfig(), token: "tok_test_1234567890", allowedHosts: map[string]bool{"127.0.0.1:8717": true}, pending: map[string]*pendingApproval{}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.runTelegramBridge(ctx, telegramConnector{Enabled: true, Token: token})
	}()
	var seenDuringHandling int64
	select {
	case seenDuringHandling = <-firstHandlingOffset:
	case <-time.After(5 * time.Second):
		cancel()
		<-done
		t.Fatal("update handling did not send its pairing response")
	}
	var nextOffset string
	select {
	case nextOffset = <-secondPollOffset:
	case <-time.After(5 * time.Second):
		cancel()
		<-done
		t.Fatal("bridge did not issue the next getUpdates poll")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Telegram bridge did not stop")
	}
	if seenDuringHandling != 0 {
		t.Fatalf("offset advanced before handling completed: %d", seenDuringHandling)
	}
	if nextOffset != "8" {
		t.Fatalf("next getUpdates offset = %q; want 8 after handling", nextOffset)
	}
}

func TestWSFrameRoundtrip(t *testing.T) {
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()
	client := &wsConn{conn: c1, br: bufio.NewReader(c1)}
	server := &wsConn{conn: c2, br: bufio.NewReader(c2)}
	go func() {
		// server → client: teks unmasked
		_, _ = server.conn.Write([]byte{0x81, 5, 'h', 'e', 'l', 'l', 'o'})
	}()
	op, payload, err := client.readMessage()
	if err != nil || op != 0x1 || string(payload) != "hello" {
		t.Fatalf("readMessage salah: %v %q %v", op, payload, err)
	}
	go func() {
		// client → server: frame masked
		_ = client.writeJSON(map[string]any{"op": 1})
	}()
	_, op2, p2, err := server.readFrame()
	if err != nil || op2 != 0x1 {
		t.Fatalf("readFrame server salah: %v %v", op2, err)
	}
	var v map[string]any
	if err := json.Unmarshal(p2, &v); err != nil || v["op"].(float64) != 1 {
		t.Fatalf("payload masked salah: %q %v", p2, err)
	}
}

// Allowlist kosong = mode pairing: bot membalas Chat ID, tidak menjalankan agent,
// dan tidak memproses update yang sama dua kali.
func TestTelegramPairingRepliesChatID(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	var mu sync.Mutex
	sent := map[int64][]string{}
	var sentCount int
	tele := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/getUpdates"):
			w.Header().Set("Content-Type", "application/json")
			// selalu kirim update_id yang sama (server nakal) untuk uji dedupe
			_, _ = w.Write([]byte(`{"ok":true,"result":[{"update_id":7,"message":{"text":"halo","chat":{"id":555}}}]}`))
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			var body struct {
				ChatID int64  `json:"chat_id"`
				Text   string `json:"text"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			sent[body.ChatID] = append(sent[body.ChatID], body.Text)
			sentCount++
			mu.Unlock()
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
		}
	}))
	defer tele.Close()
	t.Setenv("CFCODE_TELEGRAM_API", tele.URL)
	telegramRuntime.mu.Lock()
	telegramRuntime.pending = map[int64]time.Time{}
	telegramRuntime.replied = map[int64]time.Time{}
	telegramRuntime.mu.Unlock()

	s := &webServer{cfg: defaultConfig(), token: "tok_test_1234567890", allowedHosts: map[string]bool{"127.0.0.1:8717": true}, pending: map[string]*pendingApproval{}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.runTelegramBridge(ctx, telegramConnector{Enabled: true, Token: "123:ABC", AllowChatIDs: ""})
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(sent[555])
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	time.Sleep(700 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(sent[555]) == 0 {
		t.Fatal("mode pairing tidak membalas Chat ID")
	}
	if !strings.Contains(sent[555][0], "555") || !strings.Contains(sent[555][0], "Chat ID") {
		t.Fatalf("balasan pairing salah: %q", sent[555][0])
	}
	if sentCount != 1 {
		t.Fatalf("update_id 7 harus diproses sekali, terkirim %d balasan: %v", sentCount, sent)
	}
	if got := pendingTelegramChatIDs(); len(got) != 1 || got[0] != "555" {
		t.Fatalf("pending chat ids salah: %v", got)
	}
}

func TestDiscordSeenDedupe(t *testing.T) {
	discordSeen.mu.Lock()
	discordSeen.ids = map[string]bool{}
	discordSeen.last = nil
	discordSeen.mu.Unlock()
	if !markDiscordSeen("msg-1") {
		t.Fatal("pesan baru harus diproses")
	}
	if markDiscordSeen("msg-1") {
		t.Fatal("pesan duplikat harus ditolak")
	}
	if !markDiscordSeen("msg-2") {
		t.Fatal("pesan baru kedua harus diproses")
	}
}

func TestChunkMarkdownDiscordSplitsAtLineBoundary(t *testing.T) {
	lines := []string{}
	for i := 0; i < 10; i++ {
		lines = append(lines, strings.Repeat("x", 30))
	}
	text := strings.Join(lines, "\n")
	parts := chunkMarkdownDiscord(text, 100)
	if len(parts) < 2 {
		t.Fatalf("harus terpecah: %d bagian", len(parts))
	}
	for _, p := range parts {
		if n := len([]rune(p)); n > 100 {
			t.Fatalf("bagian melebihi batas: %d", n)
		}
		if strings.Contains(p, "\n\n") {
			t.Fatalf("bagian kosong tak perlu: %q", p)
		}
	}
	// baris panjang tunggal tetap dipotong
	parts2 := chunkMarkdownDiscord(strings.Repeat("y", 250), 100)
	if len(parts2) != 3 {
		t.Fatalf("baris panjang harus jadi 3 bagian, dapat %d", len(parts2))
	}
}

// sendTelegramHTML harus mengirim SEMUA potongan jawaban panjang.
func TestSendTelegramHTMLAllChunks(t *testing.T) {
	var sent []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Text string `json:"text"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		sent = append(sent, b.Text)
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":7}}`))
	}))
	defer srv.Close()
	long := strings.Repeat("a", 5000) + "TAIL-MARKER"
	id := sendTelegramHTML(context.Background(), srv.URL+"/bot1:x", 1, long)
	if id != 7 {
		t.Fatalf("message id salah: %d", id)
	}
	if len(sent) != 2 {
		t.Fatalf("harus 2 chunk terkirim, dapat %d", len(sent))
	}
	if !strings.Contains(strings.Join(sent, ""), "TAIL-MARKER") {
		t.Fatal("ekor jawaban hilang")
	}
}

// Frame WebSocket terfragmentasi (FIN=false + continuation) harus digabung.
func TestWSFragmentedFrameJoined(t *testing.T) {
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()
	client := &wsConn{conn: c1, br: bufio.NewReader(c1)}
	go func() {
		writeTestWSFrame(c2, false, 0x1, []byte(`{"part":`))
		time.Sleep(20 * time.Millisecond)
		writeTestWSFrame(c2, true, 0x0, []byte(`"rest"}`))
	}()
	op, payload, err := client.readMessage()
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if op != 0x1 || string(payload) != `{"part":"rest"}` {
		t.Fatalf("frame terfragmentasi tidak digabung: op=%d payload=%q", op, string(payload))
	}
}

func writeTestWSFrame(c net.Conn, fin bool, op byte, payload []byte) {
	b0 := op & 0x0f
	if fin {
		b0 |= 0x80
	}
	var hdr []byte
	if len(payload) <= 125 {
		hdr = []byte{b0, byte(len(payload))}
	} else {
		hdr = []byte{b0, 126, byte(len(payload) >> 8), byte(len(payload) & 0xff)}
	}
	_, _ = c.Write(append(hdr, payload...))
}

// discordSession harus berhenti saat ctx dibatalkan walau koneksi masih terbuka.
func TestDiscordSessionStopsOnCtxCancel(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		buf := make([]byte, 4096)
		_, _ = c.Read(buf)
		_, _ = c.Write([]byte("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: s3pPLMBiTxaQ9kYGzzhZRbK+xOo=\r\n\r\n"))
		writeTestWSFrame(c, true, 0x1, []byte(`{"op":10,"d":{"heartbeat_interval":60000}}`))
		time.Sleep(3 * time.Second)
	}()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ws := &wsConn{conn: c, br: bufio.NewReader(c)}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_ = (&webServer{}).discordSession(ctx, ws, "tok", map[int64]bool{1: true}, nil)
		close(done)
	}()
	time.Sleep(200 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("discordSession tidak berhenti setelah ctx dibatalkan")
	}
}
