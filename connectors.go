package main

// Connectors: Telegram bot, Discord bot, dan server MCP yang menghubungkan
// percakapan cfcode dengan layanan luar. Konfigurasi di
// ~/.cfcode/connectors.json (0600). Bridge Telegram/Discord berjalan saat
// `cfcode web` hidup; pesan masuk dijalankan lewat agent yang sama dengan
// kebijakan aman (tool mutating ditolak, butuh persetujuan manual di cfcode).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type telegramConnector struct {
	Enabled      bool   `json:"enabled"`
	Token        string `json:"token,omitempty"`
	AllowChatIDs string `json:"allow_chat_ids,omitempty"`
}

type discordConnector struct {
	Enabled      bool   `json:"enabled"`
	Token        string `json:"token,omitempty"`
	ChannelID    string `json:"channel_id,omitempty"`
	AllowUserIDs string `json:"allow_user_ids,omitempty"`
}

type mcpConnector struct {
	Servers []mcpServerConfig `json:"servers"`
}

type connectorsConfig struct {
	Telegram telegramConnector `json:"telegram"`
	Discord  discordConnector  `json:"discord"`
	MCP      mcpConnector      `json:"mcp"`
}

var connectorsMu sync.Mutex

func connectorsPath() (string, error) {
	d, err := userConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "connectors.json"), nil
}

func loadConnectors() (connectorsConfig, error) {
	var cc connectorsConfig
	p, err := connectorsPath()
	if err != nil {
		return cc, err
	}
	b, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return cc, nil
		}
		return cc, err
	}
	if err := json.Unmarshal(b, &cc); err != nil {
		_ = os.WriteFile(p+".bak", b, 0o600)
		return connectorsConfig{}, fmt.Errorf("connectors.json rusak (%v); salinan disimpan di %s.bak", err, p)
	}
	return cc, nil
}

func saveConnectors(cc connectorsConfig) error {
	p, err := connectorsPath()
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(cc, "", "  ")
	if err != nil {
		return err
	}
	// 0600 dipasang SEBELUM rename (tanpa window file token bermode 0644).
	if err := atomicWriteMode(p, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return nil
}

func maskConnectorToken(t string) string {
	t = strings.TrimSpace(t)
	if t == "" {
		return ""
	}
	if len(t) <= 10 {
		return "•••"
	}
	return t[:4] + "…" + t[len(t)-4:]
}

// hashConnectorToken dipakai untuk signature runtime (bukan untuk menyimpan
// atau menampilkan token).
func hashConnectorToken(t string) string {
	sum := sha256.Sum256([]byte(t))
	return hex.EncodeToString(sum[:8])
}

func parseConnectorIDs(s string) map[int64]bool {
	out := map[int64]bool{}
	for _, f := range strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\n' || r == '\t' || r == ';'
	}) {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		if n, err := strconv.ParseInt(f, 10, 64); err == nil {
			out[n] = true
		}
	}
	return out
}

func cleanConnectorIDList(s string) string {
	var parts []string
	for _, f := range strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\n' || r == '\t' || r == ';'
	}) {
		f = strings.TrimSpace(f)
		if f != "" {
			parts = append(parts, f)
		}
	}
	return strings.Join(parts, ",")
}

func validConnectorToken(tok string) error {
	if strings.ContainsAny(tok, " \t\r\n\x00") {
		return fmt.Errorf("token mengandung spasi/karakter tidak valid")
	}
	if len(tok) > 1024 {
		return fmt.Errorf("token terlalu panjang")
	}
	return nil
}

// ---- API /api/connectors ---------------------------------------------------

type connectorView struct {
	Telegram struct {
		Enabled        bool     `json:"enabled"`
		HasToken       bool     `json:"has_token"`
		TokenMasked    string   `json:"token_masked"`
		AllowChatIDs   string   `json:"allow_chat_ids"`
		PendingChatIDs []string `json:"pending_chat_ids,omitempty"`
	} `json:"telegram"`
	Discord struct {
		Enabled      bool   `json:"enabled"`
		HasToken     bool   `json:"has_token"`
		TokenMasked  string `json:"token_masked"`
		ChannelID    string `json:"channel_id"`
		AllowUserIDs string `json:"allow_user_ids"`
	} `json:"discord"`
	MCP struct {
		Servers []mcpServerConfig `json:"servers"`
	} `json:"mcp"`
	MCPTools  []string          `json:"mcp_tools"`
	MCPErrors map[string]string `json:"mcp_errors,omitempty"`
	Running   map[string]bool   `json:"running"`
}

func (s *webServer) handleConnectors(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		cc, err := loadConnectors()
		if err != nil {
			writeJSON(w, 500, map[string]any{"error": err.Error()})
			return
		}
		var v connectorView
		v.Telegram.Enabled = cc.Telegram.Enabled
		v.Telegram.HasToken = strings.TrimSpace(cc.Telegram.Token) != ""
		v.Telegram.TokenMasked = maskConnectorToken(cc.Telegram.Token)
		v.Telegram.AllowChatIDs = cc.Telegram.AllowChatIDs
		v.Telegram.PendingChatIDs = pendingTelegramChatIDs()
		v.Discord.Enabled = cc.Discord.Enabled
		v.Discord.HasToken = strings.TrimSpace(cc.Discord.Token) != ""
		v.Discord.TokenMasked = maskConnectorToken(cc.Discord.Token)
		v.Discord.ChannelID = cc.Discord.ChannelID
		v.Discord.AllowUserIDs = cc.Discord.AllowUserIDs
		v.MCP.Servers = cc.MCP.Servers
		if v.MCP.Servers == nil {
			v.MCP.Servers = []mcpServerConfig{}
		}
		mcpCache.mu.Lock()
		for _, e := range mcpCache.entries {
			v.MCPTools = append(v.MCPTools, e.ToolSpecRow.name)
		}
		mcpCache.mu.Unlock()
		if v.MCPTools == nil {
			v.MCPTools = []string{}
		}
		v.MCPErrors = mcpErrorsSnapshot()
		connectorsRuntime.mu.Lock()
		v.Running = map[string]bool{"telegram": connectorsRuntime.tgCancel != nil, "discord": connectorsRuntime.dcCancel != nil}
		connectorsRuntime.mu.Unlock()
		writeJSON(w, 200, v)
	case http.MethodPost:
		var body struct {
			Telegram *struct {
				Enabled      *bool   `json:"enabled"`
				Token        string  `json:"token"`
				ClearToken   bool    `json:"clear_token"`
				AllowChatIDs *string `json:"allow_chat_ids"`
			} `json:"telegram"`
			Discord *struct {
				Enabled      *bool   `json:"enabled"`
				Token        string  `json:"token"`
				ClearToken   bool    `json:"clear_token"`
				ChannelID    *string `json:"channel_id"`
				AllowUserIDs *string `json:"allow_user_ids"`
			} `json:"discord"`
			MCP *struct {
				Servers []mcpServerConfig `json:"servers"`
			} `json:"mcp"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
			writeJSON(w, 400, map[string]any{"error": "body JSON tidak valid"})
			return
		}
		connectorsMu.Lock()
		cc, err := loadConnectors()
		if err != nil {
			connectorsMu.Unlock()
			writeJSON(w, 500, map[string]any{"error": err.Error()})
			return
		}
		if body.Telegram != nil {
			if body.Telegram.Enabled != nil {
				cc.Telegram.Enabled = *body.Telegram.Enabled
			}
			if body.Telegram.ClearToken {
				cc.Telegram.Token = ""
				cc.Telegram.Enabled = false
			} else if t := strings.TrimSpace(body.Telegram.Token); t != "" {
				if verr := validConnectorToken(t); verr != nil {
					connectorsMu.Unlock()
					writeJSON(w, 400, map[string]any{"error": "token telegram: " + verr.Error()})
					return
				}
				cc.Telegram.Token = t
			}
			if body.Telegram.AllowChatIDs != nil {
				cc.Telegram.AllowChatIDs = cleanConnectorIDList(*body.Telegram.AllowChatIDs)
			}
		}
		if body.Discord != nil {
			if body.Discord.Enabled != nil {
				cc.Discord.Enabled = *body.Discord.Enabled
			}
			if body.Discord.ClearToken {
				cc.Discord.Token = ""
				cc.Discord.Enabled = false
			} else if t := strings.TrimSpace(body.Discord.Token); t != "" {
				if verr := validConnectorToken(t); verr != nil {
					connectorsMu.Unlock()
					writeJSON(w, 400, map[string]any{"error": "token discord: " + verr.Error()})
					return
				}
				cc.Discord.Token = t
			}
			if body.Discord.ChannelID != nil {
				cc.Discord.ChannelID = cleanConnectorIDList(*body.Discord.ChannelID)
			}
			if body.Discord.AllowUserIDs != nil {
				cc.Discord.AllowUserIDs = cleanConnectorIDList(*body.Discord.AllowUserIDs)
			}
		}
		if body.MCP != nil {
			if len(body.MCP.Servers) > 20 {
				connectorsMu.Unlock()
				writeJSON(w, 400, map[string]any{"error": "maksimal 20 server MCP"})
				return
			}
			seen := map[string]bool{}
			servers := make([]mcpServerConfig, 0, len(body.MCP.Servers))
			for _, srv := range body.MCP.Servers {
				srv.Name = strings.TrimSpace(srv.Name)
				srv.Command = strings.TrimSpace(srv.Command)
				if srv.Name == "" || srv.Command == "" {
					connectorsMu.Unlock()
					writeJSON(w, 400, map[string]any{"error": "setiap server MCP butuh name dan command"})
					return
				}
				if len(srv.Name) > 64 || len(srv.Command) > 512 {
					connectorsMu.Unlock()
					writeJSON(w, 400, map[string]any{"error": "nama server MCP maks 64 karakter, command maks 512 karakter"})
					return
				}
				key := sanitizeToolName(srv.Name)
				if seen[key] {
					connectorsMu.Unlock()
					writeJSON(w, 400, map[string]any{"error": "nama server MCP duplikat: " + srv.Name})
					return
				}
				seen[key] = true
				// args: trim item kosong; batasi jumlah & panjang
				if len(srv.Args) > 50 {
					srv.Args = srv.Args[:50]
				}
				for i := range srv.Args {
					srv.Args[i] = strings.TrimSpace(srv.Args[i])
				}
				servers = append(servers, srv)
			}
			cc.MCP.Servers = servers
		}
		if cc.Telegram.Enabled && strings.TrimSpace(cc.Telegram.Token) == "" {
			connectorsMu.Unlock()
			writeJSON(w, 400, map[string]any{"error": "token Telegram wajib diisi untuk mengaktifkan Telegram bot"})
			return
		}
		if cc.Discord.Enabled && strings.TrimSpace(cc.Discord.Token) == "" {
			connectorsMu.Unlock()
			writeJSON(w, 400, map[string]any{"error": "token Discord wajib diisi untuk mengaktifkan Discord bot"})
			return
		}
		if cc.Discord.Enabled && cleanConnectorIDList(cc.Discord.ChannelID) == "" && cleanConnectorIDList(cc.Discord.AllowUserIDs) == "" {
			connectorsMu.Unlock()
			writeJSON(w, 400, map[string]any{"error": "isi Channel ID atau User ID Discord yang diizinkan"})
			return
		}
		if err := saveConnectors(cc); err != nil {
			connectorsMu.Unlock()
			writeJSON(w, 500, map[string]any{"error": err.Error()})
			return
		}
		connectorsMu.Unlock()
		resetMCPCache()
		s.reconcileConnectors()
		go func() { _ = refreshMCPToolsForCurrent() }()
		writeJSON(w, 200, map[string]any{"ok": true})
	default:
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan GET/POST"})
	}
}

func refreshMCPToolsForCurrent() error {
	servers := enabledMCPServers()
	sig := mcpConfigSignature(servers)
	mcpCache.mu.Lock()
	mcpCache.refreshing = true
	mcpCache.gen++
	gen := mcpCache.gen
	mcpCache.mu.Unlock()
	refreshMCPTools(sig, servers, gen)
	return nil
}

// ---- runtime supervisor ----------------------------------------------------

type connectorRuntimeState struct {
	mu       sync.Mutex
	tgSig    string
	tgCancel context.CancelFunc
	dcSig    string
	dcCancel context.CancelFunc
}

var connectorsRuntime connectorRuntimeState

func connectorSig(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// reconcileConnectors memulai/menghentikan bridge sesuai connectors.json.
func (s *webServer) reconcileConnectors() {
	if !connectorsEnabledInThisProcess() {
		return
	}
	cc, err := loadConnectors()
	if err != nil {
		return
	}
	tgSig := ""
	if cc.Telegram.Enabled && strings.TrimSpace(cc.Telegram.Token) != "" {
		tgSig = connectorSig(hashConnectorToken(cc.Telegram.Token), cc.Telegram.AllowChatIDs)
	}
	dcSig := ""
	if cc.Discord.Enabled && strings.TrimSpace(cc.Discord.Token) != "" {
		dcSig = connectorSig(hashConnectorToken(cc.Discord.Token), cc.Discord.ChannelID, cc.Discord.AllowUserIDs)
	}
	connectorsRuntime.mu.Lock()
	if tgSig != connectorsRuntime.tgSig {
		if connectorsRuntime.tgCancel != nil {
			connectorsRuntime.tgCancel()
		}
		connectorsRuntime.tgSig = tgSig
		connectorsRuntime.tgCancel = nil
		if tgSig != "" {
			ctx, cancel := context.WithCancel(context.Background())
			connectorsRuntime.tgCancel = cancel
			go s.runTelegramBridge(ctx, cc.Telegram)
		}
	}
	if dcSig != connectorsRuntime.dcSig {
		if connectorsRuntime.dcCancel != nil {
			connectorsRuntime.dcCancel()
		}
		connectorsRuntime.dcSig = dcSig
		connectorsRuntime.dcCancel = nil
		if dcSig != "" {
			ctx, cancel := context.WithCancel(context.Background())
			connectorsRuntime.dcCancel = cancel
			go s.runDiscordBridge(ctx, cc.Discord)
		}
	}
	connectorsRuntime.mu.Unlock()
}

func stopConnectorBridges() {
	connectorsRuntime.mu.Lock()
	defer connectorsRuntime.mu.Unlock()
	if connectorsRuntime.tgCancel != nil {
		connectorsRuntime.tgCancel()
	}
	if connectorsRuntime.dcCancel != nil {
		connectorsRuntime.dcCancel()
	}
	connectorsRuntime.tgCancel = nil
	connectorsRuntime.dcCancel = nil
	connectorsRuntime.tgSig = ""
	connectorsRuntime.dcSig = ""
}

// startConnectorSupervisor hanya menjalankan bridge di proses pemilik
// connector. Di desktop, satu jendela ditunjuk sebagai pemilik (yang lain
// menerima CFCODE_CONNECTORS_DISABLED=1) supaya bot Telegram/Discord tidak
// berjalan ganda di dua jendela. Proses biasa (CLI web) tetap menjalankan
// bridge seperti biasa.
func connectorsEnabledInThisProcess() bool {
	return strings.TrimSpace(os.Getenv("CFCODE_CONNECTORS_DISABLED")) != "1"
}

func (s *webServer) startConnectorSupervisor() {
	if !connectorsEnabledInThisProcess() {
		return
	}
	go func() {
		s.reconcileConnectors()
		go func() { _ = refreshMCPToolsForCurrent() }()
		t := time.NewTicker(5 * time.Second)
		defer t.Stop()
		for range t.C {
			s.reconcileConnectors()
		}
	}()
}

func (s *webServer) agentConfig() Config {
	s.mu.Lock()
	cfg := s.cfg
	s.mu.Unlock()
	return cfg
}

// runConnectorAgent menjalankan satu pesan masuk lewat agent. Tool mutating
// (termasuk MCP) ditolak — persetujuan hanya bisa diberikan di cfcode.
// runConnectorTurn menjalankan satu turn agent untuk connector dan
// meneruskan event ke onEvent. Tool mutating (termasuk MCP) ditolak otomatis
// — persetujuan hanya bisa diberikan di cfcode. Mengembalikan error bila ada.
func (s *webServer) runConnectorTurn(ctx context.Context, msgs *[]Message, onEvent func(map[string]any)) error {
	cfg := s.agentConfig()
	// Tool mutating dari connector TIDAK boleh mewarisi auto-approve global:
	// persetujuan hanya lewat deny di bawah (selalu tolak).
	cfg.AutoApprove = false
	deny := func(name string, args map[string]any) (bool, string) {
		return false, "connector: tool butuh persetujuan manual di cfcode"
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	var emit Emitter
	if onEvent != nil {
		emit = func(kind string, data map[string]any) {
			if data == nil {
				data = map[string]any{}
			}
			data["type"] = kind
			onEvent(data)
		}
	}
	_, _, err := runAgent(cctx, cfg, msgs, deny, emit)
	_, _ = saveSession("", *msgs)
	return err
}

// ---- Telegram bridge -------------------------------------------------------

// Chat ID yang mengirim pesan saat allowlist Telegram masih kosong (mode
// pairing) — ditampilkan di UI supaya user bisa menambahkannya dengan klik.
var telegramRuntime struct {
	mu      sync.Mutex
	pending map[int64]time.Time
	replied map[int64]time.Time
}

func notePendingTelegramChat(id int64) {
	telegramRuntime.mu.Lock()
	defer telegramRuntime.mu.Unlock()
	if telegramRuntime.pending == nil {
		telegramRuntime.pending = map[int64]time.Time{}
	}
	telegramRuntime.pending[id] = time.Now()
	// batasi 20 chat terbaru
	if len(telegramRuntime.pending) > 20 {
		oldestID, oldest := int64(0), time.Now()
		for k, v := range telegramRuntime.pending {
			if v.Before(oldest) {
				oldest, oldestID = v, k
			}
		}
		delete(telegramRuntime.pending, oldestID)
	}
}

func pendingTelegramChatIDs() []string {
	telegramRuntime.mu.Lock()
	defer telegramRuntime.mu.Unlock()
	type kv struct {
		id int64
		at time.Time
	}
	var list []kv
	for id, at := range telegramRuntime.pending {
		list = append(list, kv{id, at})
	}
	// terbaru dulu
	for i := 0; i < len(list); i++ {
		for j := i + 1; j < len(list); j++ {
			if list[j].at.After(list[i].at) {
				list[i], list[j] = list[j], list[i]
			}
		}
	}
	out := make([]string, 0, len(list))
	for i, e := range list {
		if i >= 5 {
			break
		}
		out = append(out, strconv.FormatInt(e.id, 10))
	}
	return out
}

// telegramPairingReplyDue: balas petunjuk pairing maksimal sekali per 5 menit
// per chat (biar tidak spam kalau user mengirim banyak pesan).
func telegramPairingReplyDue(id int64) bool {
	telegramRuntime.mu.Lock()
	defer telegramRuntime.mu.Unlock()
	if telegramRuntime.replied == nil {
		telegramRuntime.replied = map[int64]time.Time{}
	}
	if t, ok := telegramRuntime.replied[id]; ok && time.Since(t) < 5*time.Minute {
		return false
	}
	telegramRuntime.replied[id] = time.Now()
	return true
}

func telegramAPIBase() string {
	if v := strings.TrimRight(strings.TrimSpace(os.Getenv("CFCODE_TELEGRAM_API")), "/"); v != "" {
		return v
	}
	return "https://api.telegram.org"
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return true
	case <-time.After(d):
		return false
	}
}

// telegramState: state per chat (riwayat percakapan) + antrean paralel per chat.
var telegramState struct {
	mu      sync.Mutex
	history map[int64][]Message
	running map[int64]bool
}

func telegramHistory(chat int64) []Message {
	telegramState.mu.Lock()
	defer telegramState.mu.Unlock()
	if telegramState.history == nil {
		telegramState.history = map[int64][]Message{}
	}
	return telegramState.history[chat]
}

func setTelegramHistory(chat int64, msgs []Message) {
	telegramState.mu.Lock()
	defer telegramState.mu.Unlock()
	if telegramState.history == nil {
		telegramState.history = map[int64][]Message{}
	}
	telegramState.history[chat] = msgs
}

func resetTelegramHistory(chat int64) {
	setTelegramHistory(chat, nil)
}

// connectorHistoryTail mengambil maksimal max pesan terakhir riwayat
// connector. Pesan role=tool yatim (pasangan assistant tool_calls-nya
// terpotong) dibuang supaya provider tidak menolak seluruh percakapan.
func connectorHistoryTail(hist []Message, max int) []Message {
	if len(hist) > max {
		hist = hist[len(hist)-max:]
	}
	for len(hist) > 0 && hist[0].Role == "tool" {
		hist = hist[1:]
	}
	return hist
}

func claimTelegramChat(chat int64) bool {
	telegramState.mu.Lock()
	defer telegramState.mu.Unlock()
	if telegramState.running[chat] {
		return false
	}
	if telegramState.running == nil {
		telegramState.running = map[int64]bool{}
	}
	telegramState.running[chat] = true
	return true
}

func releaseTelegramChat(chat int64) {
	telegramState.mu.Lock()
	defer telegramState.mu.Unlock()
	if telegramState.running == nil {
		telegramState.running = map[int64]bool{}
	}
	telegramState.running[chat] = false
}

// offset disimpan di ~/.cfcode/telegram-offset.json agar restart tidak
// memproses ulang pesan lama.
func telegramOffsetPath() (string, error) {
	d, err := userConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "telegram-offset.json"), nil
}

func loadTelegramOffset(token string) int64 {
	p, err := telegramOffsetPath()
	if err != nil {
		return 0
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return 0
	}
	var m map[string]int64
	if json.Unmarshal(b, &m) != nil {
		return 0
	}
	return m[hashConnectorToken(token)]
}

func saveTelegramOffset(token string, offset int64) {
	p, err := telegramOffsetPath()
	if err != nil {
		return
	}
	m := map[string]int64{}
	if b, rerr := os.ReadFile(p); rerr == nil {
		_ = json.Unmarshal(b, &m)
	}
	m[hashConnectorToken(token)] = offset
	b, _ := json.Marshal(m)
	_ = atomicWrite(p, b)
}

// handleTelegramMessage memproses satu pesan chat: penuhi antrean per chat,
// tampilkan indikator mengetik, kirim pesan live yang di-edit selama jawaban
// mengalir, lalu kirim jawaban akhir terformat HTML Telegram.
func (s *webServer) handleTelegramMessage(ctx context.Context, api string, token string, chat int64, text string) {
	if !claimTelegramChat(chat) {
		sendTelegramPlain(ctx, api, chat, "Masih memproses pesan sebelumnya — tunggu sebentar.")
		return
	}
	defer releaseTelegramChat(chat)

	trimmed := strings.TrimSpace(text)
	if trimmed == "/new" || trimmed == "/reset" {
		resetTelegramHistory(chat)
		sendTelegramPlain(ctx, api, chat, "Percakapan baru dimulai.")
		return
	}
	if trimmed == "/start" || trimmed == "/help" {
		sendTelegramPlain(ctx, api, chat, "cfcode bot siap. Kirim pesan untuk mulai. /new = percakapan baru.")
		return
	}

	// Batasi riwayat agar konteks tidak tumbuh tanpa batas; jangan memutus
	// pasangan assistant(tool_calls)/tool.
	hist := connectorHistoryTail(telegramHistory(chat), 40)
	msgs := append(append([]Message{}, hist...), Message{Role: "user", Content: trimmed})

	// Indikator "mengetik" selama agent bekerja.
	typingCtx, stopTyping := context.WithCancel(ctx)
	defer stopTyping()
	go func() {
		for {
			telegramCall(typingCtx, api, "sendChatAction", map[string]any{"chat_id": chat, "action": "typing"})
			if sleepCtx(typingCtx, 4*time.Second) {
				return
			}
		}
	}()

	var streamed strings.Builder
	var liveMsgID int64
	lastEdit := time.Time{}
	lastEditText := ""

	flushLive := func(force bool) {
		cur := strings.TrimSpace(streamed.String())
		if cur == "" {
			return
		}
		if !force && (len(cur) < 40 || time.Since(lastEdit) < 1500*time.Millisecond) {
			return
		}
		display := cur
		if rs := []rune(display); len(rs) > 3500 {
			display = string(rs[len(rs)-3500:])
		}
		display += "\n…"
		if display == lastEditText {
			return
		}
		lastEdit = time.Now()
		lastEditText = display
		if liveMsgID == 0 {
			liveMsgID = sendTelegramHTML(ctx, api, chat, display)
		} else {
			editTelegramHTML(ctx, api, chat, liveMsgID, display)
		}
	}

	err := s.runConnectorTurn(ctx, &msgs, func(ev map[string]any) {
		switch ev["type"] {
		case "delta":
			if t, ok := ev["text"].(string); ok {
				streamed.WriteString(t)
				flushLive(false)
			}
		case "tool_start":
			if n, ok := ev["name"].(string); ok {
				streamed.WriteString("\n[memanggil tool " + n + "]\n")
				flushLive(true)
			}
		case "tool_result":
			if o, ok := ev["output"].(string); ok {
				streamed.WriteString("\n[hasil tool] " + truncate(o, 600) + "\n")
				flushLive(true)
			}
		case "tool_denied":
			if n, ok := ev["name"].(string); ok {
				streamed.WriteString("\n[tool ditolak: " + n + " — butuh persetujuan di cfcode]\n")
				flushLive(true)
			}
		}
	})

	// Tentukan jawaban akhir.
	final := ""
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "assistant" && strings.TrimSpace(msgs[i].Content) != "" {
			final = msgs[i].Content
			break
		}
	}
	if final == "" {
		final = streamed.String()
	}
	if err != nil {
		if strings.TrimSpace(final) != "" {
			final += "\n\n(terhenti: " + err.Error() + ")"
		} else {
			final = "Gagal menjalankan agent: " + err.Error()
		}
	}
	if strings.TrimSpace(final) == "" {
		final = "(tidak ada jawaban)"
	}
	setTelegramHistory(chat, msgs)

	if liveMsgID != 0 {
		editTelegramHTML(ctx, api, chat, liveMsgID, final)
		// Sisa jawaban > 3500 rune dikirim sebagai pesan lanjutan.
		if utf8.RuneCountInString(final) > 3500 {
			rs := []rune(final)
			sendTelegramHTML(ctx, api, chat, string(rs[3500:]))
		}
	} else {
		sendTelegramHTML(ctx, api, chat, final)
	}
}

func telegramCall(ctx context.Context, api, method string, payload map[string]any) (int, []byte) {
	b, _ := json.Marshal(payload)
	client := &http.Client{Timeout: 30 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, api+"/"+method, strings.NewReader(string(b)))
	if err != nil {
		return 0, nil
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	return resp.StatusCode, body
}

func sendTelegramPlain(ctx context.Context, api string, chat int64, text string) {
	for _, part := range chunkRunes(text, 4000) {
		telegramCall(ctx, api, "sendMessage", map[string]any{"chat_id": chat, "text": part})
	}
}

func telegramMessageID(body []byte) int64 {
	var r struct {
		Result struct {
			MessageID int64 `json:"message_id"`
		} `json:"result"`
	}
	if json.Unmarshal(body, &r) == nil {
		return r.Result.MessageID
	}
	return 0
}

// sendTelegramHTML mengirim Markdown model sebagai HTML Telegram; bila Telegram
// menolak (400), fallback ke teks polos. Mengirim SEMUA potongan (bukan hanya
// potongan pertama) dan mengembalikan message_id pertama.
func sendTelegramHTML(ctx context.Context, api string, chat int64, markdown string) int64 {
	firstID := int64(0)
	for _, chunk := range chunkRunes(markdown, 3500) {
		html := markdownToTelegramHTML(chunk)
		code, body := telegramCall(ctx, api, "sendMessage", map[string]any{
			"chat_id": chat, "text": html, "parse_mode": "HTML",
			"link_preview_options": map[string]any{"is_disabled": true},
		})
		var mid int64
		if code == http.StatusOK {
			mid = telegramMessageID(body)
		} else {
			// 400 = parse HTML gagal → kirim plain.
			code2, body2 := telegramCall(ctx, api, "sendMessage", map[string]any{"chat_id": chat, "text": markdownToTelegramPlain(chunk)})
			if code2 == http.StatusOK {
				mid = telegramMessageID(body2)
			}
		}
		if firstID == 0 && mid != 0 {
			firstID = mid
		}
	}
	return firstID
}

func editTelegramHTML(ctx context.Context, api string, chat int64, msgID int64, markdown string) {
	// editMessageText batas 4096; potong aman ke 3500 rune.
	text := markdown
	if utf8.RuneCountInString(text) > 3500 {
		rs := []rune(text)
		text = string(rs[:3500])
	}
	html := markdownToTelegramHTML(text)
	code, _ := telegramCall(ctx, api, "editMessageText", map[string]any{
		"chat_id": chat, "message_id": msgID, "text": html, "parse_mode": "HTML",
		"link_preview_options": map[string]any{"is_disabled": true},
	})
	if code == http.StatusBadRequest {
		telegramCall(ctx, api, "editMessageText", map[string]any{
			"chat_id": chat, "message_id": msgID, "text": markdownToTelegramPlain(text),
		})
	}
}

func (s *webServer) runTelegramBridge(ctx context.Context, tc telegramConnector) {
	token := strings.TrimSpace(tc.Token)
	if token == "" {
		return
	}
	api := telegramAPIBase() + "/bot" + token
	allow := parseConnectorIDs(tc.AllowChatIDs)
	logf := func(format string, args ...any) {
		msg := fmt.Sprintf(format, args...)
		// Jangan pernah cetak token bot ke log: error *url.Error memuat URL
		// lengkap /bot<token>/... .
		if token != "" {
			msg = strings.ReplaceAll(msg, token, "***")
		}
		fmt.Fprintf(os.Stderr, "[connector telegram] %s\n", msg)
	}
	logf("bridge mulai (allowlist=%d chat)", len(allow))
	defer logf("bridge berhenti")
	client := &http.Client{Timeout: 45 * time.Second}
	// getUpdates tidak jalan selama webhook aktif → hapus webhook sekali di awal.
	if req, err := http.NewRequestWithContext(ctx, http.MethodPost, api+"/deleteWebhook", strings.NewReader("{}")); err == nil {
		req.Header.Set("Content-Type", "application/json")
		if resp, derr := client.Do(req); derr == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
		}
	}
	offset := loadTelegramOffset(token)
	for ctx.Err() == nil {
		u := fmt.Sprintf("%s/getUpdates?timeout=20&offset=%d", api, offset)
		req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if rerr != nil {
			return
		}
		resp, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			logf("getUpdates error: %v", err)
			if sleepCtx(ctx, 3*time.Second) {
				return
			}
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			logf("getUpdates HTTP %d: %.200s", resp.StatusCode, strings.TrimSpace(string(body)))
			if resp.StatusCode == http.StatusConflict {
				// Webhook aktif / instance lain memakai token yang sama.
				if req2, e2 := http.NewRequestWithContext(ctx, http.MethodPost, api+"/deleteWebhook", strings.NewReader("{}")); e2 == nil {
					req2.Header.Set("Content-Type", "application/json")
					if r2, e3 := client.Do(req2); e3 == nil {
						_, _ = io.Copy(io.Discard, io.LimitReader(r2.Body, 4096))
						_ = r2.Body.Close()
					}
				}
			}
			if sleepCtx(ctx, 5*time.Second) {
				return
			}
			continue
		}
		var upd struct {
			OK     bool `json:"ok"`
			Result []struct {
				UpdateID int64 `json:"update_id"`
				Message  *struct {
					Text string `json:"text"`
					Chat struct {
						ID int64 `json:"id"`
					} `json:"chat"`
				} `json:"message"`
			} `json:"result"`
		}
		if json.Unmarshal(body, &upd) != nil {
			if sleepCtx(ctx, 2*time.Second) {
				return
			}
			continue
		}
		for _, item := range upd.Result {
			if item.UpdateID < offset {
				continue // duplikat / sudah diproses
			}
			if item.Message != nil && strings.TrimSpace(item.Message.Text) != "" {
				chat := item.Message.Chat.ID
				text := item.Message.Text
				if len(allow) == 0 {
					// Mode pairing: belum ada allowlist → balas chat id supaya user
					// bisa menambahkannya; agent TIDAK dijalankan (tetap aman).
					notePendingTelegramChat(chat)
					if telegramPairingReplyDue(chat) {
						sendTelegramPlain(ctx, api, chat, fmt.Sprintf("cfcode: Chat ID Anda %d. Tambahkan ke cfcode → Connectors → Telegram bot → Chat ID yang diizinkan, lalu klik Simpan connectors.", chat))
					}
				} else if allow[chat] {
					// Process synchronously to preserve order; the offset isn't saved
					// until handling completes, so a crash replays this update.
					s.handleTelegramMessage(ctx, api, token, chat, text)
				}
			}
			if ctx.Err() != nil {
				return // leave this update unacknowledged so restart can replay it
			}
			offset = item.UpdateID + 1
			saveTelegramOffset(token, offset)
		}
	}
}

func chunkRunes(s string, max int) []string {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return []string{s}
	}
	var out []string
	rs := []rune(s)
	for len(rs) > 0 {
		n := max
		if len(rs) < n {
			n = len(rs)
		}
		out = append(out, string(rs[:n]))
		rs = rs[n:]
	}
	return out
}
