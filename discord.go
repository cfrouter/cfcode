package main

// Discord bot connector: koneksi Gateway WebSocket minimal (stdlib) + REST
// untuk membalas pesan. Hanya aktif kalau Connectors → Discord enabled dan
// token diisi; filter channel/user wajib agar bot tidak menjawab semua orang.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

func discordAPIBase() string {
	if v := strings.TrimRight(strings.TrimSpace(os.Getenv("CFCODE_DISCORD_API")), "/"); v != "" {
		return v
	}
	return "https://discord.com/api/v10"
}

func discordGatewayURL() string {
	if v := strings.TrimSpace(os.Getenv("CFCODE_DISCORD_GATEWAY")); v != "" {
		return v
	}
	return "wss://gateway.discord.gg/?v=10&encoding=json"
}

type wsConn struct {
	conn net.Conn
	br   *bufio.Reader
	wmu  sync.Mutex
}

const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

func dialWS(ctx context.Context, raw string) (*wsConn, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	host := u.Host
	if _, _, serr := net.SplitHostPort(host); serr != nil {
		if u.Scheme == "wss" {
			host = net.JoinHostPort(host, "443")
		} else {
			host = net.JoinHostPort(host, "80")
		}
	}
	var conn net.Conn
	if u.Scheme == "ws" {
		d := &net.Dialer{Timeout: 15 * time.Second}
		conn, err = d.DialContext(ctx, "tcp", host)
	} else {
		d := &tls.Dialer{NetDialer: &net.Dialer{Timeout: 15 * time.Second}, Config: &tls.Config{ServerName: u.Hostname(), MinVersion: tls.VersionTLS12}}
		conn, err = d.DialContext(ctx, "tcp", host)
	}
	if err != nil {
		return nil, err
	}
	keyBytes := make([]byte, 16)
	if _, err := rand.Read(keyBytes); err != nil {
		_ = conn.Close()
		return nil, err
	}
	key := base64.StdEncoding.EncodeToString(keyBytes)
	path := u.RequestURI()
	req := "GET " + path + " HTTP/1.1\r\nHost: " + u.Host + "\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: " + key + "\r\nSec-WebSocket-Version: 13\r\n\r\n"
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	if _, err := conn.Write([]byte(req)); err != nil {
		_ = conn.Close()
		return nil, err
	}
	br := bufio.NewReader(conn)
	status, err := br.ReadString('\n')
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if !strings.Contains(status, " 101 ") {
		_ = conn.Close()
		return nil, fmt.Errorf("websocket handshake gagal: %s", strings.TrimSpace(status))
	}
	var accept string
	for {
		line, lerr := br.ReadString('\n')
		if lerr != nil {
			_ = conn.Close()
			return nil, lerr
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		if strings.HasPrefix(strings.ToLower(line), "sec-websocket-accept:") {
			accept = strings.TrimSpace(line[len("sec-websocket-accept:"):])
		}
	}
	sum := sha1.Sum([]byte(key + wsGUID))
	if accept != base64.StdEncoding.EncodeToString(sum[:]) {
		_ = conn.Close()
		return nil, errors.New("websocket accept tidak cocok")
	}
	_ = conn.SetDeadline(time.Time{})
	return &wsConn{conn: conn, br: br}, nil
}

func (w *wsConn) writeFrame(opcode byte, payload []byte) error {
	w.wmu.Lock()
	defer w.wmu.Unlock()
	var hdr bytes.Buffer
	hdr.WriteByte(0x80 | (opcode & 0x0f))
	n := len(payload)
	switch {
	case n <= 125:
		hdr.WriteByte(0x80 | byte(n))
	case n <= 0xffff:
		hdr.WriteByte(0x80 | 126)
		var b [2]byte
		binary.BigEndian.PutUint16(b[:], uint16(n))
		hdr.Write(b[:])
	default:
		hdr.WriteByte(0x80 | 127)
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], uint64(n))
		hdr.Write(b[:])
	}
	mask := make([]byte, 4)
	if _, err := rand.Read(mask); err != nil {
		return err
	}
	hdr.Write(mask)
	masked := make([]byte, n)
	for i := 0; i < n; i++ {
		masked[i] = payload[i] ^ mask[i%4]
	}
	if _, err := w.conn.Write(hdr.Bytes()); err != nil {
		return err
	}
	_, err := w.conn.Write(masked)
	return err
}

func (w *wsConn) writeJSON(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return w.writeFrame(0x1, b)
}

// readFrame membaca satu frame WebSocket (server->client tidak di-mask).
// Mengembalikan juga bit FIN.
func (w *wsConn) readFrame() (bool, byte, []byte, error) {
	h := make([]byte, 2)
	if _, err := io.ReadFull(w.br, h); err != nil {
		return false, 0, nil, err
	}
	fin := h[0]&0x80 != 0
	op := h[0] & 0x0f
	masked := h[1]&0x80 != 0
	n := int64(h[1] & 0x7f)
	switch n {
	case 126:
		var b [2]byte
		if _, err := io.ReadFull(w.br, b[:]); err != nil {
			return false, 0, nil, err
		}
		n = int64(binary.BigEndian.Uint16(b[:]))
	case 127:
		var b [8]byte
		if _, err := io.ReadFull(w.br, b[:]); err != nil {
			return false, 0, nil, err
		}
		n = int64(binary.BigEndian.Uint64(b[:]))
	}
	if n < 0 || n > 8<<20 {
		return false, 0, nil, fmt.Errorf("frame websocket terlalu besar: %d", n)
	}
	var mask [4]byte
	if masked {
		if _, err := io.ReadFull(w.br, mask[:]); err != nil {
			return false, 0, nil, err
		}
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(w.br, payload); err != nil {
		return false, 0, nil, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i%4]
		}
	}
	return fin, op, payload, nil
}

// readMessage menggabungkan frame continuation sampai FIN.
func (w *wsConn) readMessage() (byte, []byte, error) {
	var out []byte
	var opcode byte
	for {
		fin, op, payload, err := w.readFrame()
		if err != nil {
			return 0, nil, err
		}
		switch op {
		case 0x8: // close
			return 0x8, payload, nil
		case 0x9: // ping → pong
			_ = w.writeFrame(0xA, payload)
			continue
		case 0xA:
			continue
		}
		if opcode == 0 {
			opcode = op
		}
		out = append(out, payload...)
		if len(out) > 8<<20 {
			return 0, nil, errors.New("pesan websocket terlalu besar")
		}
		if fin {
			return opcode, out, nil
		}
		// FIN=false → lanjutkan sampai frame continuation (op 0) dengan FIN=true.
	}
}

func (w *wsConn) Close() error { return w.conn.Close() }

// discordMessageAllowed: filter wajib — minimal salah satu dari channel atau
// user harus cocok, dan daftar yang diisi harus cocok semua (AND).
func discordMessageAllowed(channelID, authorID string, channels, users map[int64]bool) bool {
	if len(channels) == 0 && len(users) == 0 {
		return false
	}
	ch, _ := parseInt64(channelID)
	au, _ := parseInt64(authorID)
	if len(channels) > 0 && !channels[ch] {
		return false
	}
	if len(users) > 0 && !users[au] {
		return false
	}
	return true
}

func parseInt64(s string) (int64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	var n int64
	var ok = true
	for _, r := range s {
		if r < '0' || r > '9' {
			ok = false
			break
		}
		n = n*10 + int64(r-'0')
	}
	return n, ok
}

func (s *webServer) runDiscordBridge(ctx context.Context, dc discordConnector) {
	token := strings.TrimSpace(dc.Token)
	if token == "" {
		return
	}
	channels := parseConnectorIDs(dc.ChannelID)
	users := parseConnectorIDs(dc.AllowUserIDs)
	logf := func(format string, args ...any) {
		fmt.Fprintf(os.Stderr, "[connector discord] "+format+"\n", args...)
	}
	logf("bridge mulai (channel=%d user=%d)", len(channels), len(users))
	defer logf("bridge berhenti")
	for ctx.Err() == nil {
		ws, err := dialWS(ctx, discordGatewayURL())
		if err != nil {
			logf("dial gateway gagal: %v", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
			continue
		}
		err = s.discordSession(ctx, ws, token, channels, users)
		_ = ws.Close()
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			logf("sesi gateway berhenti: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(3 * time.Second):
		}
	}
}

func (s *webServer) discordSession(ctx context.Context, ws *wsConn, token string, channels, users map[int64]bool) error {
	var seq int64
	hbCtx, hbCancel := context.WithCancel(context.Background())
	defer hbCancel()
	// Saat ctx dibatalkan (connector di-disable / app ditutup / ganti token),
	// tutup koneksi agar readMessage tidak memblokir selamanya.
	stopWatch := make(chan struct{})
	defer close(stopWatch)
	go func() {
		select {
		case <-ctx.Done():
			_ = ws.Close()
		case <-stopWatch:
		}
	}()
	for {
		op, payload, err := ws.readMessage()
		if err != nil {
			return err
		}
		if op == 0x8 {
			return errors.New("discord menutup koneksi")
		}
		if op != 0x1 {
			continue
		}
		var ev struct {
			Op int             `json:"op"`
			T  string          `json:"t"`
			S  *int64          `json:"s"`
			D  json.RawMessage `json:"d"`
		}
		if err := json.Unmarshal(payload, &ev); err != nil {
			continue
		}
		if ev.S != nil {
			atomic.StoreInt64(&seq, *ev.S)
		}
		switch ev.Op {
		case 10: // Hello
			var hello struct {
				HeartbeatInterval int `json:"heartbeat_interval"`
			}
			_ = json.Unmarshal(ev.D, &hello)
			identify := map[string]any{
				"op": 2,
				"d": map[string]any{
					"token":      token,
					"intents":    512 | 4096 | 32768, // GUILD_MESSAGES | DIRECT_MESSAGES | MESSAGE_CONTENT
					"properties": map[string]any{"os": "cfcode", "browser": "cfcode", "device": "cfcode"},
				},
			}
			if err := ws.writeJSON(identify); err != nil {
				return err
			}
			interval := time.Duration(hello.HeartbeatInterval) * time.Millisecond
			if interval < 5*time.Second {
				interval = 30 * time.Second
			}
			go func() {
				t := time.NewTicker(interval)
				defer t.Stop()
				for {
					select {
					case <-hbCtx.Done():
						return
					case <-t.C:
						_ = ws.writeJSON(map[string]any{"op": 1, "d": atomic.LoadInt64(&seq)})
					}
				}
			}()
		case 1:
			_ = ws.writeJSON(map[string]any{"op": 1, "d": atomic.LoadInt64(&seq)})
		case 7: // reconnect
			return errors.New("discord minta reconnect")
		case 9:
			return errors.New("discord invalid session")
		case 0:
			if ev.T != "MESSAGE_CREATE" {
				continue
			}
			var m struct {
				ID        string `json:"id"`
				ChannelID string `json:"channel_id"`
				Content   string `json:"content"`
				Author    struct {
					ID  string `json:"id"`
					Bot bool   `json:"bot"`
				} `json:"author"`
			}
			if err := json.Unmarshal(ev.D, &m); err != nil {
				continue
			}
			if m.Author.Bot || strings.TrimSpace(m.Content) == "" {
				continue
			}
			if !discordMessageAllowed(m.ChannelID, m.Author.ID, channels, users) {
				continue
			}
			if !markDiscordSeen(m.ID) {
				continue // duplikat (mis. reconnect/resume mengirim ulang)
			}
			// Jalankan agent di goroutine supaya loop gateway (heartbeat/event
			// lain) tidak terblokir.
			go s.handleDiscordMessage(ctx, token, m.ChannelID, m.Content)
		}
	}
}

// discordSeen menyimpan ID pesan terakhir yang sudah diproses (anti duplikat).
var discordSeen struct {
	mu   sync.Mutex
	ids  map[string]bool
	last []string
}

func markDiscordSeen(id string) bool {
	if id == "" {
		return true
	}
	discordSeen.mu.Lock()
	defer discordSeen.mu.Unlock()
	if discordSeen.ids == nil {
		discordSeen.ids = map[string]bool{}
	}
	if discordSeen.ids[id] {
		return false
	}
	discordSeen.ids[id] = true
	discordSeen.last = append(discordSeen.last, id)
	if len(discordSeen.last) > 500 {
		old := discordSeen.last[0]
		discordSeen.last = discordSeen.last[1:]
		delete(discordSeen.ids, old)
	}
	return true
}

// Riwayat percakapan per channel Discord.
var discordState struct {
	mu      sync.Mutex
	history map[string][]Message
	running map[string]bool
}

func discordHistory(ch string) []Message {
	discordState.mu.Lock()
	defer discordState.mu.Unlock()
	if discordState.history == nil {
		discordState.history = map[string][]Message{}
	}
	return discordState.history[ch]
}

func setDiscordHistory(ch string, msgs []Message) {
	discordState.mu.Lock()
	defer discordState.mu.Unlock()
	if discordState.history == nil {
		discordState.history = map[string][]Message{}
	}
	discordState.history[ch] = msgs
}

func claimDiscordChannel(ch string) bool {
	discordState.mu.Lock()
	defer discordState.mu.Unlock()
	if discordState.running[ch] {
		return false
	}
	if discordState.running == nil {
		discordState.running = map[string]bool{}
	}
	discordState.running[ch] = true
	return true
}

func releaseDiscordChannel(ch string) {
	discordState.mu.Lock()
	defer discordState.mu.Unlock()
	if discordState.running == nil {
		discordState.running = map[string]bool{}
	}
	discordState.running[ch] = false
}

func discordAPI(ctx context.Context, token, method, path string, payload any) (int, []byte) {
	var body io.Reader
	if payload != nil {
		b, _ := json.Marshal(payload)
		body = strings.NewReader(string(b))
	}
	client := &http.Client{Timeout: 30 * time.Second}
	req, err := http.NewRequestWithContext(ctx, method, discordAPIBase()+path, body)
	if err != nil {
		return 0, nil
	}
	req.Header.Set("Authorization", "Bot "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	return resp.StatusCode, raw
}

func sendDiscordMessageID(ctx context.Context, token, channelID, text string) string {
	code, raw := discordAPI(ctx, token, http.MethodPost, "/channels/"+url.PathEscape(channelID)+"/messages", map[string]any{"content": text})
	if code == http.StatusOK || code == http.StatusCreated {
		var r struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(raw, &r) == nil {
			return r.ID
		}
	}
	return ""
}

func editDiscordMessage(ctx context.Context, token, channelID, msgID, text string) {
	_, _ = discordAPI(ctx, token, http.MethodPatch, "/channels/"+url.PathEscape(channelID)+"/messages/"+url.PathEscape(msgID), map[string]any{"content": text})
}

// chunkMarkdownDiscord memecah teks di batas baris agar tiap potong <= max rune.
func chunkMarkdownDiscord(s string, max int) []string {
	if max <= 0 {
		max = 1900
	}
	if utf8.RuneCountInString(s) <= max {
		return []string{s}
	}
	var out []string
	cur := ""
	for _, line := range strings.Split(s, "\n") {
		candidate := line
		if cur != "" {
			candidate = cur + "\n" + line
		}
		if utf8.RuneCountInString(candidate) <= max {
			cur = candidate
			continue
		}
		if cur != "" {
			out = append(out, cur)
			cur = ""
		}
		if utf8.RuneCountInString(line) <= max {
			cur = line
			continue
		}
		out = append(out, chunkRunes(line, max)...)
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}

func (s *webServer) handleDiscordMessage(ctx context.Context, token, channelID, text string) {
	if !claimDiscordChannel(channelID) {
		sendDiscordMessage(ctx, token, channelID, "Masih memproses pesan sebelumnya — tunggu sebentar.")
		return
	}
	defer releaseDiscordChannel(channelID)

	trimmed := strings.TrimSpace(text)
	if trimmed == "/new" || trimmed == "/reset" {
		setDiscordHistory(channelID, nil)
		sendDiscordMessage(ctx, token, channelID, "Percakapan baru dimulai.")
		return
	}
	if trimmed == "/start" || trimmed == "/help" {
		sendDiscordMessage(ctx, token, channelID, "cfcode bot siap. Kirim pesan untuk mulai. /new = percakapan baru.")
		return
	}

	// Batasi riwayat; jangan memutus pasangan assistant(tool_calls)/tool.
	hist := connectorHistoryTail(discordHistory(channelID), 40)
	msgs := append(append([]Message{}, hist...), Message{Role: "user", Content: trimmed})

	// Indikator mengetik selama agent bekerja.
	typingCtx, stopTyping := context.WithCancel(ctx)
	defer stopTyping()
	go func() {
		for {
			discordAPI(typingCtx, token, http.MethodPost, "/channels/"+url.PathEscape(channelID)+"/typing", nil)
			if sleepCtx(typingCtx, 5*time.Second) {
				return
			}
		}
	}()

	var streamed strings.Builder
	liveMsgID := ""
	lastEdit := time.Time{}
	lastEditText := ""
	flushLive := func(force bool) {
		cur := strings.TrimSpace(streamed.String())
		if cur == "" {
			return
		}
		if !force && (len(cur) < 60 || time.Since(lastEdit) < 1500*time.Millisecond) {
			return
		}
		display := cur
		const maxLive = 1900
		if utf8.RuneCountInString(display) > maxLive {
			rs := []rune(display)
			display = string(rs[len(rs)-maxLive:])
		}
		display += "\n…"
		if display == lastEditText {
			return
		}
		lastEdit = time.Now()
		lastEditText = display
		if liveMsgID == "" {
			liveMsgID = sendDiscordMessageID(ctx, token, channelID, display)
		} else {
			editDiscordMessage(ctx, token, channelID, liveMsgID, display)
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
	setDiscordHistory(channelID, msgs)

	// Kirim final: potong di batas baris, edit pesan live bila seluruh final
	// muat dalam satu pesan, sisanya dikirim sebagai pesan lanjutan.
	parts := chunkMarkdownDiscord(final, 1900)
	if liveMsgID != "" && len(parts) == 1 {
		editDiscordMessage(ctx, token, channelID, liveMsgID, parts[0])
		return
	}
	if liveMsgID != "" {
		editDiscordMessage(ctx, token, channelID, liveMsgID, parts[0])
		for _, part := range parts[1:] {
			sendDiscordMessage(ctx, token, channelID, part)
		}
		return
	}
	for _, part := range parts {
		sendDiscordMessage(ctx, token, channelID, part)
	}
}

func sendDiscordMessage(ctx context.Context, token, channelID, text string) {
	api := discordAPIBase()
	client := &http.Client{Timeout: 30 * time.Second}
	for _, part := range chunkRunes(text, 1900) {
		payload, _ := json.Marshal(map[string]any{"content": part})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, api+"/channels/"+url.PathEscape(channelID)+"/messages", strings.NewReader(string(payload)))
		if err != nil {
			return
		}
		req.Header.Set("Authorization", "Bot "+token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
		}
	}
}
