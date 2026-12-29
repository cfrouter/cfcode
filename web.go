package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

//go:embed webui
var webAssets embed.FS

type pendingApproval struct {
	name   string
	args   map[string]any
	ch     chan bool
	always bool
}

type fileReadGrant struct {
	path    string
	expires time.Time
}

type termEntry struct {
	Cmd    string `json:"cmd"`
	Output string `json:"output"`
	At     string `json:"at"`
}

type webServer struct {
	mu        sync.Mutex
	terminals []termEntry
	cfg       Config
	msgs      []Message
	busy      bool
	// sessionName = nama file sesi aktif di ~/.cfcode/sessions (kosong = belum ada).
	// Semua pesan dalam satu percakapan menimpa file yang sama.
	sessionName string
	// approveAlways = user menekan "Selalu izinkan" untuk sesi Web ini
	// (tidak ditulis ke config; hilang saat Sesi baru / reset / load sesi lain).
	approveAlways bool
	abort         context.CancelFunc // membatalkan turn yang sedang berjalan (/api/abort)
	token         string
	allowedHosts  map[string]bool
	pendingM      sync.Mutex
	pending       map[string]*pendingApproval
	readGrantM    sync.Mutex
	readGrants    map[string]fileReadGrant
	sseMu         sync.Mutex // ResponseWriter/Flusher tidak aman untuk goroutine ganda
	// Cache daftar sesi: polling /api/sessions tidak perlu decode ulang file
	// yang tidak berubah.
	sessMu    sync.Mutex
	sessSig   string
	sessCache []byte
	// cfgFileSig/cfgFileAt: perubahan config.json dari proses lain (jendela
	// desktop kedua = server cfcode lain dengan HOME yang sama) dimuat ulang
	// di request berikutnya, bukan menunggu restart.
	cfgFileSig string
	cfgFileAt  time.Time
	// Cache daftar file untuk autocomplete "@" (hindari walk ulang tiap ketikan).
	fileIdxMu    sync.Mutex
	fileIdxRoot  string
	fileIdxAt    time.Time
	fileIdxFiles []string
	// connectorsActive: bridge Telegram/Discord boleh jalan di proses ini.
	// Di desktop hanya satu jendela pemilik; bisa dipindah runtime lewat
	// POST /api/connectors/active tanpa restart server.
	connectorsActive atomic.Bool
	// turnCheckpoint = checkpoint yang dibuat sebelum turn berjalan (disimpan
	// setelah turn selesai / gagal karena nama sesinya baru diketahui saat itu).
	turnCheckpoint *checkpoint
	// preTurnMsgs = riwayat percakapan sebelum pesan user turn ini (dasar checkpoint).
	preTurnMsgs []Message
}

var webToken string

// titleMu melindungi operasi baca-ubah-tulis file .titles.json (rename/delete)
// agar dua request bersamaan tidak saling menimpa.
var titleMu sync.Mutex
var configMu sync.Mutex

var (
	onceNonceMu sync.Mutex
	onceNonce   string
)

// setOnceNonce menyiapkan nonce sekali pakai (dipakai `cfcode desktop` supaya
// token sesi tidak pernah muncul sebagai argumen baris perintah browser).
func setOnceNonce(n string) {
	onceNonceMu.Lock()
	onceNonce = n
	onceNonceMu.Unlock()
}

func consumeOnceNonce(n string) bool {
	if n == "" {
		return false
	}
	onceNonceMu.Lock()
	defer onceNonceMu.Unlock()
	if onceNonce != "" && tokenEqual(n, onceNonce) {
		onceNonce = ""
		return true
	}
	return false
}

var webTokenOnce sync.Once

func ensureWebToken() string {
	webTokenOnce.Do(func() {
		if v := os.Getenv("CFCODE_ONCE_NONCE"); v != "" {
			setOnceNonce(v)
		}
		if v := os.Getenv("CFCODE_WEB_TOKEN"); len(v) >= 16 {
			webToken = v
		} else {
			if v := os.Getenv("CFCODE_WEB_TOKEN"); v != "" {
				fmt.Fprintf(os.Stderr, "peringatan: CFCODE_WEB_TOKEN terlalu pendek (<16 karakter), memakai token acak")
			}
			webToken = randHex(24)
		}
	})
	return webToken
}

// tokenEqual membandingkan token secara constant-time.
// sessionCookie membuat cookie sesi Web UI. MaxAge 30 hari supaya PWA yang
// dipasang (standalone) tetap bisa dibuka setelah browser ditutup; token tetap
// berganti tiap proses server.
// Nama cookie memuat prefiks token supaya dua instance cfcode di host yang sama
// (port berbeda — mis. dua jendela desktop) tidak saling menimpa cookie.
func sessionCookie(token string) *http.Cookie {
	name := "cfcode_token"
	if len(token) >= 8 {
		name = "cfcode_token_" + token[:8]
	}
	return &http.Cookie{Name: name, Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 30 * 24 * 3600}
}

func isCfcodeCookieName(name string) bool {
	return name == "cfcode_token" || strings.HasPrefix(name, "cfcode_token_")
}

// tokenFromRequest mengambil token sesi dari header atau cookie yang cocok
// dengan token instance ini (cookie instance lain diabaikan).
func (s *webServer) tokenFromRequest(r *http.Request) string {
	if t := r.Header.Get("X-Cfcode-Token"); t != "" {
		return t
	}
	for _, c := range r.Cookies() {
		if isCfcodeCookieName(c.Name) && tokenEqual(c.Value, s.token) {
			return c.Value
		}
	}
	for _, c := range r.Cookies() {
		if isCfcodeCookieName(c.Name) {
			return c.Value
		}
	}
	return ""
}

// hasSessionCookie true bila request membawa cookie token instance ini.
func (s *webServer) hasSessionCookie(r *http.Request) bool {
	for _, c := range r.Cookies() {
		if isCfcodeCookieName(c.Name) && tokenEqual(c.Value, s.token) {
			return true
		}
	}
	return false
}

func tokenEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func newWebServer(cfg Config, allowedHosts []string) *webServer {
	hosts := map[string]bool{}
	for _, h := range allowedHosts {
		hosts[strings.ToLower(h)] = true
	}
	tok := ensureWebToken()
	setActiveSecrets(cfg.APIKey, tok)
	s := &webServer{cfg: cfg, token: tok, allowedHosts: hosts, pending: map[string]*pendingApproval{}}
	s.connectorsActive.Store(connectorsEnabledInThisProcess())
	return s
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func randID() string {
	return randHex(6)
}

func (s *webServer) emitSSE(w http.ResponseWriter, fl http.Flusher, kind string, data map[string]any) {
	if data == nil {
		data = map[string]any{}
	}
	data["type"] = kind
	b, _ := json.Marshal(data)
	s.sseMu.Lock()
	defer s.sseMu.Unlock()
	// Deadline tulis: client yang macet (tab dibekukan / koneksi TCP nyangkut)
	// tidak boleh membuat handler menggantung selamanya → s.busy ikut nyangkut
	// dan semua aksi lain mentok "Tunggu permintaan selesai".
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(15 * time.Second))
	if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
		s.mu.Lock()
		cancel := s.abort
		s.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		return
	}
	fl.Flush()
}

func (s *webServer) handleConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case "GET":
		s.mu.Lock()
		cfg := s.cfg
		nMsgs := len(s.msgs)
		ctxTok := contextTokens(s.msgs)
		busy := s.busy
		approveAlways := s.approveAlways
		s.mu.Unlock()
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, map[string]any{
			"app":            "cfcode",
			"model":          cfg.Model,
			"base_url":       cfg.BaseURL,
			"auto_approve":   cfg.AutoApprove,
			"approve_always": approveAlways,
			"has_key":        cfg.APIKey != "",
			"version":        Version,
			"workspace":      workspaceRoot(),
			"full_access":    cfg.FullAccess,
			"max_turns":      cfg.MaxTurns,
			"context_limit":  configContextLimit(cfg),
			"context":        map[string]any{"tokens": ctxTok, "limit": configContextLimit(cfg), "messages": nMsgs},
			"busy":           busy,
			"plan_mode":      planModeEnabled(),
		})
	case "POST":
		configMu.Lock()
		defer configMu.Unlock()
		var body struct {
			Model        string `json:"model"`
			BaseURL      string `json:"base_url"`
			APIKey       string `json:"api_key"`
			AutoApprove  *bool  `json:"auto_approve"`
			FullAccess   *bool  `json:"full_access"`
			MaxTurns     *int   `json:"max_turns"`
			ContextLimit *int   `json:"context_limit"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
			writeJSON(w, 400, map[string]any{"error": "body JSON tidak valid"})
			return
		}
		if body.MaxTurns != nil && (*body.MaxTurns < minMaxTurns || *body.MaxTurns > maxTurnsLimit) {
			writeJSON(w, 400, map[string]any{"error": fmt.Sprintf("max_turns harus %d..%d", minMaxTurns, maxTurnsLimit)})
			return
		}
		if body.ContextLimit != nil && (*body.ContextLimit < minContextLimit || *body.ContextLimit > maxContextLimit) {
			writeJSON(w, 400, map[string]any{"error": fmt.Sprintf("context_limit harus %d..%d", minContextLimit, maxContextLimit)})
			return
		}
		if body.BaseURL != "" {
			if err := validateBaseURL(body.BaseURL); err != nil {
				writeJSON(w, 400, map[string]any{"error": err.Error()})
				return
			}
		}
		body.Model = strings.TrimSpace(body.Model)
		body.BaseURL = strings.TrimSpace(body.BaseURL)
		body.APIKey = strings.TrimSpace(body.APIKey)
		if strings.ContainsAny(body.APIKey, "\r\n\x00") {
			writeJSON(w, 400, map[string]any{"error": "API key mengandung karakter tidak valid"})
			return
		}
		s.mu.Lock()
		cfg := s.cfg
		s.mu.Unlock()
		if body.Model != "" {
			cfg.Model = body.Model
		}
		if body.BaseURL != "" {
			cfg.BaseURL = strings.TrimRight(body.BaseURL, "/")
		}
		if body.APIKey != "" {
			cfg.APIKey = body.APIKey
		}
		if body.AutoApprove != nil {
			cfg.AutoApprove = *body.AutoApprove
		}
		if body.FullAccess != nil {
			cfg.FullAccess = *body.FullAccess
		}
		if body.MaxTurns != nil {
			cfg.MaxTurns = *body.MaxTurns
		}
		if body.ContextLimit != nil {
			cfg.ContextLimit = *body.ContextLimit
		}
		// Simpan berbasis file (bukan hasil overlay env) supaya nilai yang
		// hanya datang dari env (key/base_url/model) tidak ikut tertulis ke disk.
		// Field hanya ditulis bila user benar-benar mengirim nilai yang berbeda
		// dari nilai overlay env.
		fileCfg, err := loadFileConfig()
		if err != nil {
			writeJSON(w, 500, map[string]any{"error": "gagal membaca konfigurasi: " + err.Error()})
			return
		}
		envBase, envModel, envKey, envAuto, envFull := envConfigOverlay()
		if body.Model != "" && !(envModel != "" && body.Model == envModel) {
			fileCfg.Model = cfg.Model
		}
		if body.BaseURL != "" && !(envBase != "" && strings.TrimRight(strings.TrimSpace(body.BaseURL), "/") == envBase) {
			fileCfg.BaseURL = cfg.BaseURL
		}
		// Bool: hanya lewati bila env benar-benar diset DAN nilai yang dikirim sama
		// dengan nilai env. Kalau env tidak diset, perubahan ke false harus
		// tersimpan agar auto_approve/full_access bisa dimatikan dari Web UI.
		envAutoSet := strings.TrimSpace(os.Getenv("CFCODE_AUTO_APPROVE")) != ""
		envFullSet := strings.TrimSpace(os.Getenv("CFCODE_FULL_ACCESS")) != ""
		if body.AutoApprove != nil && !(envAutoSet && *body.AutoApprove == envAuto) {
			fileCfg.AutoApprove = cfg.AutoApprove
		}
		if body.FullAccess != nil && !(envFullSet && *body.FullAccess == envFull) {
			fileCfg.FullAccess = cfg.FullAccess
		}
		if body.MaxTurns != nil {
			fileCfg.MaxTurns = cfg.MaxTurns
		}
		if body.ContextLimit != nil {
			fileCfg.ContextLimit = cfg.ContextLimit
		}
		if body.APIKey != "" && body.APIKey != envKey {
			fileCfg.APIKey = body.APIKey
		}
		if err := s.commitConfig(cfg, fileCfg, body.AutoApprove != nil && !*body.AutoApprove, saveConfig); err != nil {
			writeJSON(w, 500, map[string]any{"error": "gagal menyimpan konfigurasi: " + err.Error()})
			return
		}
		if body.APIKey != "" && body.APIKey != envKey {
			setActiveSecrets(body.APIKey)
		}
		writeJSON(w, 200, map[string]any{"ok": true, "model": cfg.Model})
	default:
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan GET/POST"})
	}
}

// commitConfig saves a complete candidate before publishing it to runtime.
// Persistence can be injected to verify that failure leaves state untouched.
func (s *webServer) commitConfig(candidate, fileCfg Config, clearApproveAlways bool, persist func(Config) error) error {
	if err := persist(fileCfg); err != nil {
		return err
	}
	s.cfgFileSig = configFileSignature(fileCfg)
	s.cfgFileAt = time.Now()
	s.mu.Lock()
	s.cfg = candidate
	setFullAccess(candidate.FullAccess)
	if clearApproveAlways {
		s.approveAlways = false
	}
	s.mu.Unlock()
	return nil
}

// configFileSignature: sidik isi config yang disimpan; dipakai untuk mendeteksi
// perubahan dari proses lain (desktop 2 jendela = 2 proses server, HOME sama).
func configFileSignature(cfg Config) string {
	b, err := json.Marshal(normalizeConfig(cfg))
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// reloadConfigIfChanged memuat ulang config dari disk bila config.json diubah
// proses lain. Dicek paling sering tiap 500ms. Nilai dari env tetap di-overlay.
func (s *webServer) reloadConfigIfChanged() {
	s.mu.Lock()
	lastAt := s.cfgFileAt
	s.mu.Unlock()
	if !lastAt.IsZero() && time.Since(lastAt) < 500*time.Millisecond {
		return
	}
	fileCfg, err := loadFileConfig()
	if err != nil {
		return
	}
	sig := configFileSignature(fileCfg)
	s.mu.Lock()
	s.cfgFileAt = time.Now()
	if s.cfgFileSig == "" {
		s.cfgFileSig = sig
		s.mu.Unlock()
		return
	}
	if s.cfgFileSig == sig {
		s.mu.Unlock()
		return
	}
	s.cfgFileSig = sig
	next := applyConfigOverlay(fileCfg)
	s.cfg = next
	setFullAccess(next.FullAccess)
	s.mu.Unlock()
	if next.APIKey != "" {
		setActiveSecrets(next.APIKey)
	}
}

// handleUsage mengembalikan pemakaian & kuota key produksi (portal dashboard).
func (s *webServer) handleUsage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan GET"})
		return
	}
	s.mu.Lock()
	cfg := s.cfg
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	info := fetchUsage(ctx, cfg, r.URL.Query().Get("fresh") == "1")
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, info)
}

// handleModels: daftar model dari upstream (GET).
func (s *webServer) handleModels(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan GET"})
		return
	}
	s.mu.Lock()
	cfg := s.cfg
	s.mu.Unlock()
	ids, err := listModels(cfg)
	if err != nil {
		writeJSON(w, 502, map[string]any{"error": err.Error(), "models": []string{}})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]any{"models": ids, "current": cfg.Model})
}

// handleAbort membatalkan turn yang sedang berjalan (tombol Stop di Web UI).
func (s *webServer) handleAbort(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan POST"})
		return
	}
	s.mu.Lock()
	cancel := s.abort
	running := s.busy
	s.mu.Unlock()
	if cancel == nil || !running {
		writeJSON(w, 200, map[string]any{"ok": true, "running": false})
		return
	}
	cancel()
	writeJSON(w, 200, map[string]any{"ok": true, "running": true})
}

func (s *webServer) handleReset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan POST"})
		return
	}
	s.mu.Lock()
	if s.busy {
		s.mu.Unlock()
		writeJSON(w, 409, map[string]any{"error": "masih ada permintaan yang berjalan; tunggu selesai"})
		return
	}
	s.msgs = nil
	s.sessionName = ""
	s.approveAlways = false
	s.terminals = nil
	s.mu.Unlock()
	s.pendingM.Lock()
	for id, p := range s.pending {
		select {
		case p.ch <- false:
		default:
		}
		delete(s.pending, id)
	}
	s.pendingM.Unlock()
	writeJSON(w, 200, map[string]any{"ok": true})
}

// handleCompact meringkas riwayat percakapan yang sekarang (sama seperti
// /compact di REPL) saat tidak ada turn berjalan.
func (s *webServer) handleCompact(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan POST"})
		return
	}
	s.mu.Lock()
	if s.busy {
		s.mu.Unlock()
		writeJSON(w, 409, map[string]any{"error": "masih ada permintaan yang berjalan; tunggu selesai"})
		return
	}
	before := len(s.msgs)
	beforeTok := contextTokens(s.msgs)
	out, ok := compactMessages(s.msgs, 8)
	if ok {
		s.msgs = out
	}
	after := len(s.msgs)
	afterTok := contextTokens(s.msgs)
	limit := configContextLimit(s.cfg)
	s.mu.Unlock()
	writeJSON(w, 200, map[string]any{
		"compacted":     ok,
		"before":        before,
		"messages":      after,
		"tokens_before": beforeTok,
		"tokens":        afterTok,
		"limit":         limit,
	})
}

// handleConnectorsActive menyalakan/mematikan bridge Telegram/Discord pada
// proses ini tanpa restart (dipakai desktop saat memindahkan kepemilikan
// connector antar jendela).
func (s *webServer) handleConnectorsActive(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan POST"})
		return
	}
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil {
		writeJSON(w, 400, map[string]any{"error": "body JSON tidak valid"})
		return
	}
	s.connectorsActive.Store(body.Enabled)
	if body.Enabled {
		go s.reconcileConnectors()
	} else {
		stopConnectorBridges()
	}
	writeJSON(w, 200, map[string]any{"ok": true, "enabled": body.Enabled})
}

// handlePlanMode menyalakan/mematikan mode rencana (agent hanya membaca dan
// menyusun rencana; tool yang mengubah diblokir).
func (s *webServer) handlePlanMode(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan POST"})
		return
	}
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil {
		writeJSON(w, 400, map[string]any{"error": "body JSON tidak valid"})
		return
	}
	setPlanMode(body.Enabled)
	writeJSON(w, 200, map[string]any{"ok": true, "enabled": planModeEnabled()})
}

// handleShell menjalankan perintah shell atas permintaan user langsung (prefix
// "!" di komposer Web UI) — tanpa approval karena user yang mengetik sendiri.
// Output dibatasi 128 KB untuk keperluan tampilan.
func (s *webServer) handleShell(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan POST"})
		return
	}
	var body struct {
		Command string `json:"command"`
		Confirm bool   `json:"confirm"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, 400, map[string]any{"error": "body JSON tidak valid"})
		return
	}
	cmd := strings.TrimSpace(body.Command)
	if cmd == "" {
		writeJSON(w, 400, map[string]any{"error": "command kosong"})
		return
	}
	if !body.Confirm && dangerousShellCommand(cmd) {
		writeJSON(w, 400, map[string]any{"error": "perintah berisiko butuh konfirmasi", "need_confirm": true})
		return
	}
	out := toolRunCommandCtx(r.Context(), map[string]any{"command": cmd, "timeout_s": 60})
	const maxShow = 128 << 10
	if len(out) > maxShow {
		cut := maxShow
		for cut > 0 && !utf8.RuneStart(out[cut]) {
			cut--
		}
		out = out[:cut] + "\n… (output dipotong)"
	}
	writeJSON(w, 200, map[string]any{"ok": !strings.HasPrefix(out, "error:"), "command": cmd, "output": out})
}

// dangerousShellCommand: pola perintah yang berpotensi merusak — /api/shell
// wajib menyertakan confirm=true sebelum menjalankannya.
var dangerousShellRe = regexp.MustCompile(`(?i)(\brm\s+(-[a-z]*[rf]|--recursive|--force)|\bsudo\b|\bdd\s+if=|\bmkfs|\bchmod\s+-R\s+777|\bchown\s+-R|:\(\)\s*\{|\bkill\s+-9|\bshutdown\b|\breboot\b|\bformat\b|\bdel\s+/[sq])`)

func dangerousShellCommand(cmd string) bool {
	return dangerousShellRe.MatchString(cmd)
}

// handlePermissionMode: set mode izin Ask / Approve for Me / Full Access dalam
// satu panggilan, sekaligus mencabut approve_always (Selalu izinkan) sesi.
func (s *webServer) handlePermissionMode(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan POST"})
		return
	}
	var body struct {
		Mode string `json:"mode"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil {
		writeJSON(w, 400, map[string]any{"error": "body JSON tidak valid"})
		return
	}
	mode := strings.ToLower(strings.TrimSpace(body.Mode))
	var autoApprove, fullAccess bool
	switch mode {
	case "ask":
		autoApprove, fullAccess = false, false
	case "approve":
		autoApprove, fullAccess = true, false
	case "full":
		autoApprove, fullAccess = true, true
	default:
		writeJSON(w, 400, map[string]any{"error": "mode harus ask|approve|full"})
		return
	}
	configMu.Lock()
	defer configMu.Unlock()
	s.mu.Lock()
	cfg := s.cfg
	s.mu.Unlock()
	cfg.AutoApprove = autoApprove
	cfg.FullAccess = fullAccess
	fileCfg, err := loadFileConfig()
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": "gagal membaca konfigurasi: " + err.Error()})
		return
	}
	fileCfg.AutoApprove = autoApprove
	fileCfg.FullAccess = fullAccess
	if err := s.commitConfig(cfg, fileCfg, mode == "ask", saveConfig); err != nil {
		writeJSON(w, 500, map[string]any{"error": "gagal menyimpan konfigurasi: " + err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "mode": mode, "auto_approve": autoApprove, "full_access": fullAccess})
}

// handleFileIndex mendaftar file workspace untuk autocomplete "@" di komposer.
func (s *webServer) handleFileIndex(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan GET"})
		return
	}
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	root := workspaceRoot()
	now := time.Now()
	s.fileIdxMu.Lock()
	if s.fileIdxRoot == root && !s.fileIdxAt.IsZero() && now.Sub(s.fileIdxAt) < 5*time.Second {
		cached := append([]string(nil), s.fileIdxFiles...)
		s.fileIdxMu.Unlock()
		writeJSON(w, 200, map[string]any{"files": filterFileIndex(cached, q)})
		return
	}
	var all []string
	seen := 0
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d == nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if p != root && (strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor" || name == "dist" || name == "build") {
				return filepath.SkipDir
			}
			return nil
		}
		seen++
		if seen > 20000 {
			return fs.SkipAll
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return nil
		}
		all = append(all, filepath.ToSlash(rel))
		return nil
	})
	s.fileIdxRoot = root
	s.fileIdxAt = now
	s.fileIdxFiles = all
	s.fileIdxMu.Unlock()
	writeJSON(w, 200, map[string]any{"files": filterFileIndex(all, q)})
}

// filterFileIndex memfilter path hasil cache berdasarkan kata kunci (maks 30,
// path pendek dulu / cocok nama file diutamakan).
func filterFileIndex(all []string, q string) []string {
	var out []string
	for _, rel := range all {
		if q == "" || strings.Contains(strings.ToLower(rel), q) {
			out = append(out, rel)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if len(out[i]) != len(out[j]) {
			return len(out[i]) < len(out[j])
		}
		return out[i] < out[j]
	})
	if len(out) > 30 {
		out = out[:30]
	}
	if out == nil {
		out = []string{}
	}
	return out
}

func (s *webServer) handleApprove(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan POST"})
		return
	}
	var body struct {
		ID     string `json:"id"`
		Allow  bool   `json:"allow"`
		Always bool   `json:"always"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, 400, map[string]any{"error": "body JSON tidak valid"})
		return
	}
	s.pendingM.Lock()
	p, ok := s.pending[body.ID]
	if ok {
		delete(s.pending, body.ID)
	}
	s.pendingM.Unlock()
	if !ok {
		writeJSON(w, 404, map[string]any{"error": "persetujuan tidak ditemukan / kedaluwarsa"})
		return
	}
	if body.Always && body.Allow {
		// "Selalu izinkan" hanya untuk sesi berjalan; tidak pernah menulis ke config.
		p.always = true
	}
	select {
	case p.ch <- body.Allow:
	default:
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *webServer) handleChat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan POST"})
		return
	}
	var body struct {
		Text     string   `json:"text"`
		Backends []string `json:"backends"`
		Images   []Upload `json:"images"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&body); err != nil {
		writeJSON(w, 400, map[string]any{"error": "body JSON tidak valid"})
		return
	}
	text := strings.TrimSpace(body.Text)
	// Lampiran gambar yang valid (maks 4) divalidasi di awal supaya pesan
	// berisi gambar saja (tanpa teks) tetap boleh dikirim.
	var imgList []Upload
	for _, im := range body.Images {
		if len(imgList) >= 4 {
			break
		}
		if _, _, ierr := resolveUpload(im.Path); ierr == nil {
			imgList = append(imgList, im)
		}
	}
	if text == "" && len(imgList) == 0 {
		writeJSON(w, 400, map[string]any{"error": "pesan kosong"})
		return
	}
	if text == "" {
		text = "(lihat gambar)"
	}
	known := map[string]bool{}
	var knownNames []string
	for _, sp := range backendDefaults() {
		known[sp.Name] = true
		knownNames = append(knownNames, sp.Name)
	}
	var fan []string
	seenBackend := map[string]bool{}
	for _, b := range body.Backends {
		b = strings.TrimSpace(strings.ToLower(b))
		if b == "" || b == "cfcode" {
			continue
		}
		if !known[b] {
			writeJSON(w, 400, map[string]any{"error": "backend tidak dikenal: " + b + " (tersedia: " + strings.Join(knownNames, ", ") + ")"})
			return
		}
		if seenBackend[b] {
			continue
		}
		seenBackend[b] = true
		fan = append(fan, b)
	}
	s.mu.Lock()
	if s.busy {
		s.mu.Unlock()
		writeJSON(w, 409, map[string]any{"error": "masih ada permintaan yang berjalan"})
		return
	}
	s.busy = true
	cfg := s.cfg
	if s.approveAlways {
		cfg.AutoApprove = true
	}
	ctx, cancel := context.WithCancel(r.Context())
	s.abort = cancel
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.busy = false
		s.abort = nil
		s.mu.Unlock()
		cancel()
	}()

	fl, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, 500, map[string]any{"error": "streaming tidak didukung"})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(200)

	// Awalan "ultracode: " menyalakan orkestrasi multi-agent untuk turn ini saja.
	restoreUltra := func() {}
	if m := strings.ToLower(strings.TrimSpace(text)); strings.HasPrefix(m, "ultracode:") || strings.HasPrefix(m, "ultraloop:") {
		prev := ultracodeEnabled()
		setUltracodeMode(true)
		restoreUltra = func() { setUltracodeMode(prev) }
	}
	defer restoreUltra()

	s.mu.Lock()
	preMsgs := make([]Message, len(s.msgs))
	copy(preMsgs, s.msgs)
	s.msgs = append(s.msgs, Message{Role: "user", Content: text, Images: imgList})
	// Salin slice: runAgent mengubah msgs (mis. menimpa system prompt di index 0
	// dan append) di luar s.mu, sehingga GET /api/config yang membaca s.msgs
	// (contextTokens) bisa race. s.msgs hanya diganti di akhir turn.
	msgs := make([]Message, len(s.msgs))
	copy(msgs, s.msgs)
	s.preTurnMsgs = preMsgs
	s.turnCheckpoint = nil
	s.mu.Unlock()

	approver := func(name string, args map[string]any) (bool, string) {
		if planModeEnabled() && !isReadOnlyTool(name) {
			return false, "diblokir: mode rencana aktif (hanya tool baca yang diizinkan)"
		}
		id := randID()
		p := &pendingApproval{name: name, args: args, ch: make(chan bool, 1)}
		s.pendingM.Lock()
		s.pending[id] = p
		s.pendingM.Unlock()
		defer func() {
			s.pendingM.Lock()
			delete(s.pending, id)
			s.pendingM.Unlock()
		}()
		evApproval := map[string]any{"id": id, "name": name, "args": redactSecrets(describeArgs(name, args))}
		if d := approvalDiff(name, args); d != "" {
			evApproval["diff"] = redactSecrets(d)
		}
		s.emitSSE(w, fl, "approval", evApproval)
		select {
		case ok := <-p.ch:
			if ok {
				if p.always {
					return true, "always"
				}
				return true, ""
			}
			return false, "ditolak pengguna di Web UI"
		case <-time.After(300 * time.Second):
			s.emitSSE(w, fl, "approval_expired", map[string]any{"id": id})
			return false, "waktu persetujuan habis"
		case <-ctx.Done():
			return false, "dibatalkan / client disconnect"
		}
	}

	// state tool per backend (fan-out menulis dari beberapa goroutine).
	var toolStateMu sync.Mutex
	curTool := map[string]string{}
	curCmd := map[string]string{}
	backendOf := func(data map[string]any) string {
		if b, ok := data["backend"].(string); ok {
			return b
		}
		return ""
	}
	emit := func(kind string, data map[string]any) {
		be := backendOf(data)
		toolStateMu.Lock()
		switch kind {
		case "tool_start":
			if n, ok := data["name"].(string); ok {
				curTool[be] = n
			}
			if a, ok := data["args"].(string); ok {
				data["args"] = redactSecrets(a)
			}
			if d, ok := data["detail"].(string); ok {
				data["detail"] = redactSecrets(d)
				if curTool[be] == "run_command" {
					curCmd[be] = strings.TrimPrefix(data["detail"].(string), "command:\n")
				}
			}
		case "tool_result":
			if out, ok := data["output"].(string); ok {
				safe := redactSecrets(out)
				data["output"] = truncate(safe, 4000)
				if curTool[be] == "run_command" {
					s.mu.Lock()
					s.terminals = append(s.terminals, termEntry{Cmd: curCmd[be], Output: truncate(safe, 8000), At: time.Now().Format(time.RFC3339)})
					if len(s.terminals) > 30 {
						s.terminals = s.terminals[len(s.terminals)-30:]
					}
					s.mu.Unlock()
				}
			}
		}
		toolStateMu.Unlock()
		s.emitSSE(w, fl, kind, data)
	}

	var stats runStats
	var err error
	if len(fan) == 0 {
		_, stats, err = runAgent(ctx, cfg, &msgs, approver, emit)
		if stats.AlwaysChosen {
			s.mu.Lock()
			if !s.approveAlways {
				s.approveAlways = true
			}
			s.mu.Unlock()
		}
	} else {
		results := fanOut(ctx, cfg, fan, text, emit)
		stats.Turns = 1
		answers := fanOutAnswer(results)
		anyError := false
		for _, r := range results {
			if r.Error != "" {
				anyError = true
			}
		}
		if strings.TrimSpace(answers) != "" || anyError {
			// Content tetap format lama supaya konteks model nyambung; Subs
			// dipakai UI/export untuk menggambar ulang blok per backend.
			msgs = append(msgs, Message{Role: "assistant", Content: externalAnswerMarker + answers, Subs: results})
		}
	}
	{
		cp := newCheckpoint(s.preTurnMsgs, text, "")
		cp.Files = checkpointFilesFromSnaps(stats.ChangedFiles)
		s.turnCheckpoint = &cp
	}
	s.mu.Lock()
	s.msgs = msgs
	s.mu.Unlock()
	if err != nil {
		// Simpan sesi parsial: pesan user + output yang sudah ada tidak hilang
		// dari sidebar walaupun turn ini gagal.
		s.mu.Lock()
		curName := s.sessionName
		s.mu.Unlock()
		if p, serr := saveSession(curName, msgs); serr == nil {
			if cp := s.turnCheckpoint; cp != nil {
				_ = appendCheckpoint(filepath.Base(p), *cp)
				s.turnCheckpoint = nil
			}
			s.mu.Lock()
			s.sessionName = filepath.Base(p)
			s.mu.Unlock()
			s.emitSSE(w, fl, "session", map[string]any{"path": p, "turns": stats.Turns})
		}
		if errors.Is(err, context.Canceled) {
			s.emitSSE(w, fl, "error", map[string]any{"message": "dibatalkan"})
			return
		}
		s.emitSSE(w, fl, "error", map[string]any{"message": err.Error()})
		return
	}
	s.mu.Lock()
	curName := s.sessionName
	s.mu.Unlock()
	if p, err := saveSession(curName, msgs); err == nil {
		if cp := s.turnCheckpoint; cp != nil {
			_ = appendCheckpoint(filepath.Base(p), *cp)
			s.turnCheckpoint = nil
		}
		s.mu.Lock()
		s.sessionName = filepath.Base(p)
		s.mu.Unlock()
		s.emitSSE(w, fl, "session", map[string]any{"path": p, "turns": stats.Turns})
	} else {
		s.emitSSE(w, fl, "session", map[string]any{"turns": stats.Turns})
	}
}

func webReadPath(raw string) (string, error) {
	p, err := resolvePath(raw)
	if err == nil {
		return p, nil
	}
	if raw == "" {
		return "", err
	}
	abs, aerr := filepath.Abs(filepath.Clean(raw))
	if aerr != nil {
		return "", err
	}
	resolved, rerr := filepath.EvalSymlinks(abs)
	if rerr != nil {
		return "", err
	}
	return resolved, nil
}

func (s *webServer) handleFileUndo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan POST"})
		return
	}
	var body struct {
		ID string `json:"undo_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
		writeJSON(w, 400, map[string]any{"error": "body JSON tidak valid"})
		return
	}
	snap, ok := takeFileUndo(body.ID)
	if !ok {
		writeJSON(w, 404, map[string]any{"error": "snapshot undo tidak ditemukan atau kedaluwarsa"})
		return
	}
	cur, err := readFileInRootLimit(workspaceRoot(), snap.path, 8<<20)
	if err != nil {
		writeJSON(w, 409, map[string]any{"error": "file berubah atau tidak bisa dibaca"})
		return
	}
	if sha256.Sum256(cur) != snap.afterHash {
		writeJSON(w, 409, map[string]any{"error": "file sudah berubah setelah tool selesai; undo dibatalkan"})
		return
	}
	if !snap.existed {
		if err := os.Remove(snap.path); err != nil && !os.IsNotExist(err) {
			writeJSON(w, 500, map[string]any{"error": err.Error()})
			return
		}
	} else if err := writeFileAtomicInRoot(workspaceRoot(), snap.path, snap.before); err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "path": snap.path})
}

func (s *webServer) issueFileReadGrant(path string) string {
	id := randID()
	s.readGrantM.Lock()
	if s.readGrants == nil {
		s.readGrants = make(map[string]fileReadGrant)
	}
	now := time.Now()
	for k, g := range s.readGrants {
		if now.After(g.expires) {
			delete(s.readGrants, k)
		}
	}
	s.readGrants[id] = fileReadGrant{path: filepath.Clean(path), expires: now.Add(60 * time.Second)}
	s.readGrantM.Unlock()
	return id
}

func (s *webServer) consumeFileReadGrant(id, path string) bool {
	if id == "" {
		return false
	}
	s.readGrantM.Lock()
	defer s.readGrantM.Unlock()
	g, ok := s.readGrants[id]
	delete(s.readGrants, id)
	return ok && time.Now().Before(g.expires) && filepath.Clean(path) == g.path
}

func (s *webServer) handleFileReadGrant(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan POST"})
		return
	}
	var body struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
		writeJSON(w, 400, map[string]any{"error": "body JSON tidak valid"})
		return
	}
	full, err := webReadPath(body.Path)
	if err != nil {
		writeJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	if withinRoot(workspaceRoot(), full) {
		writeJSON(w, 400, map[string]any{"error": "path masih di dalam workspace"})
		return
	}
	writeJSON(w, 200, map[string]any{"grant": s.issueFileReadGrant(full)})
}

// handleFiles: daftar isi direktori (untuk panel Files di UI).
func (s *webServer) handleFiles(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan GET"})
		return
	}
	rel := r.URL.Query().Get("path")
	target := rel
	if target == "" {
		target = "."
	}
	full, err := webReadPath(target)
	if err != nil {
		writeJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	if !withinRoot(workspaceRoot(), full) {
		grant := r.URL.Query().Get("grant")
		if !s.consumeFileReadGrant(grant, full) {
			writeJSON(w, 403, map[string]any{"error": "di luar workspace; minta persetujuan eksplisit", "outside": true})
			return
		}
	}
	type dirResult struct {
		entries []os.DirEntry
		err     error
	}
	chDir := make(chan dirResult, 1)
	go func() {
		if withinRoot(workspaceRoot(), full) {
			df, derr := openDirBeneath(workspaceRoot(), full)
			if derr != nil {
				chDir <- dirResult{nil, derr}
				return
			}
			entries, rerr := df.ReadDir(-1)
			_ = df.Close()
			chDir <- dirResult{entries, rerr}
			return
		}
		e, derr := os.ReadDir(full)
		chDir <- dirResult{e, derr}
	}()
	var entries []os.DirEntry
	select {
	case r := <-chDir:
		if r.err != nil {
			writeJSON(w, 400, map[string]any{"error": r.err.Error()})
			return
		}
		entries = r.entries
	case <-time.After(5 * time.Second):
		writeJSON(w, 504, map[string]any{"error": "direktori terlalu lambat dibaca (timeout 5s)"})
		return
	}
	type item struct {
		Name string `json:"name"`
		Dir  bool   `json:"dir"`
		Size int64  `json:"size"`
	}
	out := []item{}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		fi, _ := e.Info()
		var sz int64
		if fi != nil {
			sz = fi.Size()
		}
		out = append(out, item{Name: e.Name(), Dir: e.IsDir(), Size: sz})
	}
	// direktori dulu, lalu nama (O(n log n), batasi sebelum sort)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Dir != out[j].Dir {
			return out[i].Dir
		}
		return out[i].Name < out[j].Name
	})
	if len(out) > 400 {
		out = out[:400]
	}
	root := workspaceRoot()
	relOut, err := filepath.Rel(root, full)
	if err != nil || strings.HasPrefix(relOut, "..") {
		relOut = full
	}
	if relOut == "." {
		relOut = ""
	}
	writeJSON(w, 200, map[string]any{"path": relOut, "entries": out})
}

// handleFile: isi file teks (preview di panel Files).
func (s *webServer) handleFile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan GET"})
		return
	}
	rel := r.URL.Query().Get("path")
	full, err := webReadPath(rel)
	if err != nil {
		writeJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	if !withinRoot(workspaceRoot(), full) {
		grant := r.URL.Query().Get("grant")
		if !s.consumeFileReadGrant(grant, full) {
			writeJSON(w, 403, map[string]any{"error": "di luar workspace; minta persetujuan eksplisit", "outside": true})
			return
		}
	}
	info, err := os.Stat(full)
	if err != nil {
		writeJSON(w, 404, map[string]any{"error": err.Error()})
		return
	}
	if info.IsDir() || !info.Mode().IsRegular() {
		writeJSON(w, 400, map[string]any{"error": "bukan file biasa"})
		return
	}
	if info.Size() > 400<<10 {
		writeJSON(w, 413, map[string]any{"error": "file terlalu besar untuk pratinjau"})
		return
	}
	b, err := readFileInRootLimit(workspaceRoot(), full, 400<<10)
	if err != nil {
		code := 500
		if strings.Contains(err.Error(), "symlink ditolak") {
			code = 400
		}
		writeJSON(w, code, map[string]any{"error": err.Error()})
		return
	}
	if !utf8.Valid(b) || bytes.IndexByte(b[:min(len(b), 2048)], 0) >= 0 {
		writeJSON(w, 415, map[string]any{"error": "file biner (bukan teks)"})
		return
	}
	writeJSON(w, 200, map[string]any{"path": rel, "content": string(b)})
}

func (s *webServer) handleTerminals(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan GET"})
		return
	}
	s.mu.Lock()
	list := append([]termEntry(nil), s.terminals...)
	s.mu.Unlock()
	if list == nil {
		list = []termEntry{}
	}
	writeJSON(w, 200, map[string]any{"entries": list})
}

// fanOut menjalankan prompt yang sama di beberapa backend eksternal secara
// paralel dan mengalirkan setiap output dengan label. Mengembalikan daftar
// hasil per backend (urutan mengikuti daftar backends) supaya bisa disimpan
// di sesi dan digambar ulang di UI.
func fanOut(ctx context.Context, cfg Config, backends []string, prompt string, emit Emitter) []SubResult {
	ctx, cancel := context.WithTimeout(ctx, backendTimeout)
	defer cancel()
	var wg sync.WaitGroup
	results := make([]SubResult, len(backends))
	runOne := func(i int, name string, fn func(context.Context) (string, error)) {
		emit("sub_start", map[string]any{"name": name, "backend": name})
		go func() {
			defer wg.Done()
			defer func() {
				if rec := recover(); rec != nil {
					msg := fmt.Sprintf("panic: %v", rec)
					emit("sub_end", map[string]any{"name": name, "backend": name, "error": msg})
					results[i] = SubResult{Name: name, Error: msg}
				}
			}()
			text, err := fn(ctx)
			final := strings.TrimSpace(text)
			if err != nil {
				emit("sub_end", map[string]any{"name": name, "backend": name, "error": err.Error(), "chars": len(text)})
				results[i] = SubResult{Name: name, Text: final, Error: err.Error(), Chars: len(text)}
				return
			}
			emit("sub_end", map[string]any{"name": name, "backend": name, "chars": len(text)})
			results[i] = SubResult{Name: name, Text: final, Chars: len(text)}
		}()
	}
	wg.Add(len(backends))
	for i, name := range backends {
		n := name
		runOne(i, n, func(c context.Context) (string, error) {
			sub := func(kind string, data map[string]any) {
				data["backend"] = n
				emit(kind, data)
			}
			return runBackend(c, cfg, n, prompt, sub)
		})
	}
	wg.Wait()
	emit("done", map[string]any{"text": "semua backend selesai", "backends": backends})
	return results
}

// externalAnswerMarker = penanda pesan assistant hasil fan-out backend eksternal
// di dalam Content (dipakai konteks model). UI/export memakai Subs untuk
// tampilan, jadi penanda ini tidak ditampilkan mentah ke user.
const externalAnswerMarker = "[hasil backend eksternal]\n"

// fanOutAnswer menyusun teks gabungan jawaban backend eksternal untuk konteks
// model (format lama yang dikirim ke upstream).
func fanOutAnswer(results []SubResult) string {
	var answers strings.Builder
	for _, r := range results {
		if strings.TrimSpace(r.Text) != "" {
			fmt.Fprintf(&answers, "\n## %s\n%s\n", r.Name, strings.TrimSpace(r.Text))
		}
	}
	return answers.String()
}

func (s *webServer) handleBackends(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan GET"})
		return
	}
	writeJSON(w, 200, map[string]any{"backends": detectBackends()})
}

func (s *webServer) handlePlugins(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan GET"})
		return
	}
	list := currentPlugins()
	type pluginView struct {
		Name        string `json:"name"`
		Folder      string `json:"folder"`
		Version     string `json:"version"`
		Description string `json:"description"`
		Author      string `json:"author"`
		Enabled     bool   `json:"enabled"`
		Error       string `json:"error,omitempty"`
		Skills      int    `json:"skills"`
		Commands    int    `json:"commands"`
		Tools       int    `json:"tools"`
	}
	out := []pluginView{}
	for _, p := range list {
		out = append(out, pluginView{
			Name: p.Manifest.Name, Folder: filepath.Base(p.Dir), Version: p.Manifest.Version, Description: p.Manifest.Description,
			Author: p.Manifest.Author, Enabled: p.Enabled, Error: p.Error,
			Skills: len(p.Manifest.Skills), Commands: len(p.Manifest.Commands), Tools: len(p.Manifest.Tools),
		})
	}
	dir, _ := pluginsDir()
	cmds := map[string]any{}
	for name, c := range pluginCommands() {
		cmds[name] = map[string]any{"description": c.Description, "prompt": c.Prompt}
	}
	writeJSON(w, 200, map[string]any{"plugins": out, "dir": dir, "commands": pluginCommandNames(), "commandMap": cmds})
}

func pluginCommandNames() []string {
	var names []string
	for name := range pluginCommands() {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (s *webServer) handlePluginToggle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan POST"})
		return
	}
	var body struct {
		Name    string `json:"name"`
		Enabled bool   `json:"enabled"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, 400, map[string]any{"error": "body JSON tidak valid"})
		return
	}
	if err := setPluginEnabled(body.Name, body.Enabled); err != nil {
		writeJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// handlePluginScaffold membuat folder plugin contoh (menu "Buat plugin Anda").
// Body opsional { "name": "nama-plugin" } untuk memberi nama; default my-plugin.
func (s *webServer) handlePluginScaffold(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan POST"})
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil && err.Error() != "EOF" {
		writeJSON(w, 400, map[string]any{"error": "body JSON tidak valid"})
		return
	}
	name, dir, err := scaffoldPlugin(body.Name)
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "name": name, "dir": dir})
}

// handleSessions mengembalikan daftar sesi tersimpan (tanpa isi lengkap).
func (s *webServer) handleSessions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan GET"})
		return
	}
	dir, err := sessionDir()
	if err != nil {
		writeJSON(w, 200, map[string]any{"sessions": []any{}})
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		writeJSON(w, 200, map[string]any{"sessions": []any{}})
		return
	}
	// Signature murah (nama|ukuran|mtime) untuk semua file sesi + .titles.json.
	// Kalau sama dengan cache terakhir, keluarkan JSON tersimpan tanpa decode ulang.
	var sigB strings.Builder
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "session-") || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		if fi, ierr := e.Info(); ierr == nil {
			fmt.Fprintf(&sigB, "%s|%d|%d;", e.Name(), fi.Size(), fi.ModTime().UnixNano())
		}
	}
	if tp, terr := sessionTitlesPath(); terr == nil {
		if fi, serr := os.Stat(tp); serr == nil {
			fmt.Fprintf(&sigB, "t|%d|%d", fi.ModTime().UnixNano(), fi.Size())
		}
	}
	sig := sigB.String()
	s.sessMu.Lock()
	if s.sessSig == sig && s.sessCache != nil {
		cached := s.sessCache
		s.sessMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(cached)
		return
	}
	s.sessMu.Unlock()
	type sessInfo struct {
		Name    string `json:"name"`
		Title   string `json:"title"`
		Updated string `json:"updated"`
		Turns   int    `json:"turns"`
	}
	titles := loadSessionTitles()
	list := []sessInfo{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "session-") || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		full := filepath.Join(dir, e.Name())
		info, err := os.Lstat(full)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 32<<20 {
			continue
		}
		// Decode bertahap (maks 2 MB): judul + jumlah turn cukup dari awal file,
		// tidak perlu memuat sesi 32 MB penuh ke memori untuk tiap polling.
		f, ferr := os.Open(full)
		if ferr != nil {
			continue
		}
		dec := json.NewDecoder(io.LimitReader(f, 2<<20))
		if _, terr := dec.Token(); terr != nil {
			_ = f.Close()
			continue
		}
		title := "(tanpa judul)"
		turns := 0
		for dec.More() {
			var m Message
			if derr := dec.Decode(&m); derr != nil {
				break
			}
			if m.Role == "user" && title == "(tanpa judul)" {
				if t := sessionTitleFrom(m.Content); t != "" {
					title = t
				}
			}
			if m.Role == "assistant" {
				turns++
			}
		}
		_ = f.Close()
		updated := ""
		if fi, err := e.Info(); err == nil {
			updated = fi.ModTime().Format(time.RFC3339)
		}
		if custom := titles[e.Name()]; custom != "" {
			title = custom
		}
		list = append(list, sessInfo{Name: e.Name(), Title: title, Updated: updated, Turns: turns})
	}
	// terbaru dulu (mtime dari nama file session-<ts>-<rand>, fallback nama)
	sort.Slice(list, func(i, j int) bool {
		if list[i].Updated != list[j].Updated {
			return list[i].Updated > list[j].Updated
		}
		return list[i].Name > list[j].Name
	})
	if len(list) > 100 {
		list = list[:100]
	}
	payload, _ := json.Marshal(map[string]any{"sessions": list})
	s.sessMu.Lock()
	s.sessSig = sig
	s.sessCache = payload
	s.sessMu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(payload)
}

// handleSessionDelete menghapus satu file sesi dari ~/.cfcode/sessions.
func (s *webServer) handleSessionDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan POST"})
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, 400, map[string]any{"error": "body JSON tidak valid"})
		return
	}
	name, ok := validSessionName(body.Name)
	if !ok {
		writeJSON(w, 400, map[string]any{"error": "nama sesi tidak valid"})
		return
	}
	dir, err := sessionDir()
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	full := filepath.Join(dir, name)
	info, err := os.Lstat(full)
	if err != nil || !info.Mode().IsRegular() {
		writeJSON(w, 404, map[string]any{"error": "sesi tidak ditemukan"})
		return
	}
	s.mu.Lock()
	if s.busy {
		s.mu.Unlock()
		writeJSON(w, 409, map[string]any{"error": "masih ada permintaan yang berjalan"})
		return
	}
	if err := os.Remove(full); err != nil {
		s.mu.Unlock()
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	if s.sessionName == name {
		s.sessionName = ""
		s.msgs = nil
	}
	s.mu.Unlock()
	// Buang judul kustom di .titles.json supaya tidak menumpuk entri yatim.
	titleMu.Lock()
	if titles := loadSessionTitles(); titles != nil {
		if _, ok := titles[name]; ok {
			delete(titles, name)
			_ = saveSessionTitles(titles)
		}
	}
	titleMu.Unlock()
	writeJSON(w, 200, map[string]any{"ok": true, "deleted": name})
}

// sessionTitlesPath = file peta nama sesi → judul kustom (rename).
func sessionTitlesPath() (string, error) {
	dir, err := sessionDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, ".titles.json"), nil
}

func loadSessionTitles() map[string]string {
	p, err := sessionTitlesPath()
	if err != nil {
		return nil
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	m := map[string]string{}
	_ = json.Unmarshal(b, &m)
	return m
}

func saveSessionTitles(m map[string]string) error {
	p, err := sessionTitlesPath()
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err := atomicWrite(p, append(b, '\n')); err != nil {
		return err
	}
	return os.Chmod(p, 0o600)
}

// validSessionName memastikan nama file sesi aman (tidak path traversal,
// tidak bisa menyisipkan header/karakter kontrol lewat nama file).
func validSessionName(raw string) (string, bool) {
	name := filepath.Base(raw)
	if !strings.HasPrefix(name, "session-") || !strings.HasSuffix(name, ".json") || name != raw {
		return "", false
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '-' || r == '_' || r == '.':
		default:
			return "", false
		}
	}
	return name, true
}

// handleSessionRename mengubah judul tampilan satu sesi (disimpan di .titles.json).
func (s *webServer) handleSessionRename(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan POST"})
		return
	}
	var body struct {
		Name  string `json:"name"`
		Title string `json:"title"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, 400, map[string]any{"error": "body JSON tidak valid"})
		return
	}
	name, ok := validSessionName(body.Name)
	if !ok {
		writeJSON(w, 400, map[string]any{"error": "nama sesi tidak valid"})
		return
	}
	title := strings.TrimSpace(body.Title)
	if rs := []rune(title); len(rs) > 80 {
		title = string(rs[:80])
	}
	dir, err := sessionDir()
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	info, err := os.Lstat(filepath.Join(dir, name))
	if err != nil || !info.Mode().IsRegular() {
		writeJSON(w, 404, map[string]any{"error": "sesi tidak ditemukan"})
		return
	}
	titleMu.Lock()
	titles := loadSessionTitles()
	if titles == nil {
		titles = map[string]string{}
	}
	if title == "" {
		delete(titles, name)
	} else {
		titles[name] = title
	}
	err = saveSessionTitles(titles)
	titleMu.Unlock()
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "name": name, "title": title})
}

// handleSessionExport mengunduh satu sesi sebagai Markdown.
func (s *webServer) handleSessionExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan GET"})
		return
	}
	name, ok := validSessionName(r.URL.Query().Get("name"))
	if !ok {
		writeJSON(w, 400, map[string]any{"error": "nama sesi tidak valid"})
		return
	}
	dir, err := sessionDir()
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	full := filepath.Join(dir, name)
	info, err := os.Lstat(full)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 32<<20 {
		writeJSON(w, 404, map[string]any{"error": "sesi tidak ditemukan"})
		return
	}
	b, err := os.ReadFile(full)
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	var msgs []Message
	if err := json.Unmarshal(b, &msgs); err != nil {
		writeJSON(w, 400, map[string]any{"error": "file sesi rusak"})
		return
	}
	var sb strings.Builder
	title := loadSessionTitles()[name]
	if title == "" {
		for _, m := range msgs {
			if m.Role == "user" && strings.TrimSpace(m.Content) != "" {
				if t := sessionTitleFrom(m.Content); t != "" {
					title = t
					break
				}
			}
		}
	}
	if title == "" {
		title = name
	}
	fmt.Fprintf(&sb, "# %s\n\n", title)
	for _, m := range msgs {
		switch m.Role {
		case "user":
			fmt.Fprintf(&sb, "## User\n\n%s\n\n", m.Content)
		case "assistant":
			if len(m.Subs) > 0 {
				// Fan-out backend eksternal: tulis per backend, tanpa penanda mentah.
				for _, sr := range m.Subs {
					fmt.Fprintf(&sb, "## %s\n\n", sr.Name)
					if strings.TrimSpace(sr.Text) != "" {
						fmt.Fprintf(&sb, "%s\n\n", sr.Text)
					}
					if sr.Error != "" {
						fmt.Fprintf(&sb, "_gagal: %s_\n\n", sr.Error)
					}
				}
				continue
			}
			if strings.TrimSpace(m.Content) != "" {
				fmt.Fprintf(&sb, "## cfcode\n\n%s\n\n", m.Content)
			}
			for _, tc := range m.ToolCalls {
				fmt.Fprintf(&sb, "- tool `%s`: `%s`\n", tc.Function.Name, strings.ReplaceAll(strings.ReplaceAll(tc.Function.Arguments, "\n", " "), "`", "'"))
			}
			if len(m.ToolCalls) > 0 {
				sb.WriteString("\n")
			}
		}
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	safeName := strings.TrimSuffix(name, ".json") + ".md"
	safeName = strings.Map(func(r rune) rune {
		if r == '"' || r == '\\' || r < 0x20 || r == 0x7f {
			return '_'
		}
		return r
	}, safeName)
	w.Header().Set("Content-Disposition", `attachment; filename="`+safeName+`"`)
	_, _ = w.Write([]byte(sb.String()))
}

// handleSessionLoad memuat satu sesi ke percakapan aktif (bisa dilanjutkan).
func (s *webServer) handleSessionLoad(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan POST"})
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, 400, map[string]any{"error": "body JSON tidak valid"})
		return
	}
	name, ok := validSessionName(body.Name)
	if !ok {
		writeJSON(w, 400, map[string]any{"error": "nama sesi tidak valid"})
		return
	}
	dir, err := sessionDir()
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	full := filepath.Join(dir, name)
	info, err := os.Lstat(full)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 32<<20 {
		writeJSON(w, 400, map[string]any{"error": "sesi tidak valid"})
		return
	}
	b, err := os.ReadFile(full)
	if err != nil {
		writeJSON(w, 404, map[string]any{"error": "sesi tidak ditemukan"})
		return
	}
	var msgs []Message
	if err := json.Unmarshal(b, &msgs); err != nil {
		writeJSON(w, 400, map[string]any{"error": "file sesi rusak"})
		return
	}
	s.mu.Lock()
	if s.busy {
		s.mu.Unlock()
		writeJSON(w, 409, map[string]any{"error": "masih ada permintaan yang berjalan"})
		return
	}
	s.msgs = msgs
	s.sessionName = name
	s.approveAlways = false
	s.terminals = nil
	s.mu.Unlock()
	type toolView struct {
		Name string `json:"name"`
		Args string `json:"args"`
	}
	type msgView struct {
		Role   string      `json:"role"`
		Text   string      `json:"text"`
		Tools  []toolView  `json:"tools,omitempty"`
		Subs   []SubResult `json:"subs,omitempty"`
		Images []Upload    `json:"images,omitempty"`
	}
	view := []msgView{}
	for _, m := range msgs {
		switch m.Role {
		case "user":
			view = append(view, msgView{Role: "user", Text: m.Content, Images: m.Images})
		case "assistant":
			v := msgView{Role: "assistant", Text: m.Content, Subs: m.Subs}
			for _, tc := range m.ToolCalls {
				args, _ := parseArgs(tc.Function.Arguments)
				v.Tools = append(v.Tools, toolView{Name: tc.Function.Name, Args: describeArgs(tc.Function.Name, args)})
			}
			view = append(view, v)
		}
	}
	writeJSON(w, 200, map[string]any{"ok": true, "name": name, "messages": view})
}

func isLoopbackHostport(addr string) bool {
	h, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if h == "" || h == "0.0.0.0" || h == "::" {
		return false
	}
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func allowedHostsFor(addr string) []string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil
	}
	hosts := []string{
		"127.0.0.1:" + port,
		"localhost:" + port,
		"[::1]:" + port,
	}
	if ip := net.ParseIP(host); ip != nil {
		hosts = append(hosts, net.JoinHostPort(host, port))
	}
	if os.Getenv("CFCODE_ALLOW_REMOTE") == "1" {
		// Mode remote: izinkan semua alamat lokal mesin ini (Host header dari browser).
		if ifaces, err := net.InterfaceAddrs(); err == nil {
			for _, a := range ifaces {
				if ipnet, ok := a.(*net.IPNet); ok && ipnet.IP.To4() != nil {
					hosts = append(hosts, net.JoinHostPort(ipnet.IP.String(), port))
				}
			}
		}
	}
	return hosts
}

func (s *webServer) securityMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy",
			"default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")

		host := strings.ToLower(r.Host)
		if !s.allowedHosts[host] {
			writeJSON(w, 403, map[string]any{"error": "host tidak diizinkan"})
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			allowedOrigin := false
			for h := range s.allowedHosts {
				if strings.EqualFold(origin, "http://"+h) {
					allowedOrigin = true
					break
				}
			}
			if !allowedOrigin {
				writeJSON(w, 403, map[string]any{"error": "origin tidak diizinkan"})
				return
			}
		}
		if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
			writeJSON(w, 403, map[string]any{"error": "cross-site request ditolak"})
			return
		}

		if strings.HasPrefix(r.URL.Path, "/api/") {
			token := s.tokenFromRequest(r)
			if q := r.URL.Query().Get("t"); q != "" && tokenEqual(q, s.token) {
				token = s.token
				http.SetCookie(w, sessionCookie(s.token))
			}
			if !tokenEqual(token, s.token) {
				writeJSON(w, 401, map[string]any{"error": "token sesi tidak valid — buka URL lengkap dari terminal"})
				return
			}
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				ct := strings.ToLower(r.Header.Get("Content-Type"))
				if !strings.HasPrefix(ct, "application/json") {
					writeJSON(w, 415, map[string]any{"error": "Content-Type harus application/json"})
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

var (
	indexOnce sync.Once
	indexPage []byte
	assetVer  string
)

// indexHTML mengembalikan index.html dengan query versi pada /app.js dan
// /style.css. Tujuan: saat pengguna memperbarui aplikasi, service worker lama
// (cache-first) tidak bisa mencampur HTML baru dengan JS/CSS lama — URL aset
// berubah begitu isi aset berubah.
func indexHTML() ([]byte, string) {
	indexOnce.Do(func() {
		raw, _ := webAssets.ReadFile("webui/index.html")
		appJS, _ := webAssets.ReadFile("webui/app.js")
		css, _ := webAssets.ReadFile("webui/style.css")
		h := sha256.New()
		h.Write(appJS)
		h.Write(css)
		assetVer = hex.EncodeToString(h.Sum(nil))[:10]
		s := string(raw)
		s = strings.ReplaceAll(s, `href="/style.css"`, `href="/style.css?v=`+assetVer+`"`)
		s = strings.ReplaceAll(s, `src="/app.js"`, `src="/app.js?v=`+assetVer+`"`)
		indexPage = []byte(s)
	})
	return indexPage, assetVer
}

// webURL membentuk URL lengkap dengan token sesi untuk dibuka user/jendela app.
func webURL(addr string) string {
	return "http://" + addr + "/?t=" + ensureWebToken()
}

func serveWeb(cfg Config, addr string) error {
	if !isLoopbackHostport(addr) {
		if os.Getenv("CFCODE_ALLOW_REMOTE") != "1" {
			return fmt.Errorf("menolak bind ke %s: cfcode web hanya untuk loopback (127.0.0.1). Set CFCODE_ALLOW_REMOTE=1 bila benar-benar diperlukan", addr)
		}
		fmt.Fprintln(os.Stderr, "PERINGATAN: bind non-loopback diizinkan lewat CFCODE_ALLOW_REMOTE=1 — server tidak memakai TLS, jangan dibuka ke jaringan publik")
	}
	setFullAccess(cfg.FullAccess)
	// Listen dulu supaya `--port 0` (port acak dari OS) ketahuan nomor port aslinya;
	// Host allowlist & URL yang dicetak harus memakai port aktual.
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	addr = ln.Addr().String()
	hosts := allowedHostsFor(addr)
	s := newWebServer(cfg, hosts)
	s.startAutomationScheduler()
	s.startConnectorSupervisor()
	mux := http.NewServeMux()
	sub, err := fs.Sub(webAssets, "webui")
	if err != nil {
		_ = ln.Close()
		return err
	}
	fileServer := http.FileServer(http.FS(sub))
	// Config bisa diubah proses lain (jendela desktop kedua) — muat ulang bila
	// file berubah sebelum request ditangani.
	mux.HandleFunc("/api/config", func(w http.ResponseWriter, r *http.Request) {
		s.reloadConfigIfChanged()
		s.handleConfig(w, r)
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, r *http.Request) {
		s.reloadConfigIfChanged()
		s.handleChat(w, r)
	})
	mux.HandleFunc("/api/models", func(w http.ResponseWriter, r *http.Request) {
		s.reloadConfigIfChanged()
		s.handleModels(w, r)
	})
	mux.HandleFunc("/api/usage", func(w http.ResponseWriter, r *http.Request) {
		s.reloadConfigIfChanged()
		s.handleUsage(w, r)
	})
	mux.HandleFunc("/api/reset", s.handleReset)
	mux.HandleFunc("/api/abort", s.handleAbort)
	mux.HandleFunc("/api/compact", s.handleCompact)
	mux.HandleFunc("/api/connectors/active", s.handleConnectorsActive)
	mux.HandleFunc("/api/plan-mode", s.handlePlanMode)
	mux.HandleFunc("/api/shell", s.handleShell)
	mux.HandleFunc("/api/permission-mode", s.handlePermissionMode)
	mux.HandleFunc("/api/git/status", s.handleGitStatus)
	mux.HandleFunc("/api/git/diff", s.handleGitDiff)
	mux.HandleFunc("/api/git/stage", s.handleGitStage)
	mux.HandleFunc("/api/git/commit", s.handleGitCommit)
	mux.HandleFunc("/api/connectors/import-mcp", s.handleImportMCP)
	mux.HandleFunc("/api/upload", s.handleUpload)
	mux.HandleFunc("/api/upload/file", s.handleUploadFile)
	mux.HandleFunc("/api/checkpoints", s.handleCheckpoints)
	mux.HandleFunc("/api/checkpoints/restore", s.handleCheckpointRestore)
	mux.HandleFunc("/api/ultracode", s.handleUltracode)
	mux.HandleFunc("/api/files/index", s.handleFileIndex)
	mux.HandleFunc("/api/sessions/delete", s.handleSessionDelete)
	mux.HandleFunc("/api/sessions/rename", s.handleSessionRename)
	mux.HandleFunc("/api/sessions/export", s.handleSessionExport)
	mux.HandleFunc("/api/approve", s.handleApprove)
	mux.HandleFunc("/api/sessions", s.handleSessions)
	mux.HandleFunc("/api/sessions/load", s.handleSessionLoad)
	mux.HandleFunc("/api/files", s.handleFiles)
	mux.HandleFunc("/api/file", s.handleFile)
	mux.HandleFunc("/api/file/read-grant", s.handleFileReadGrant)
	mux.HandleFunc("/api/file/undo", s.handleFileUndo)
	mux.HandleFunc("/api/terminals", s.handleTerminals)
	mux.HandleFunc("/api/backends", s.handleBackends)
	mux.HandleFunc("/api/connectors", s.handleConnectors)
	mux.HandleFunc("/api/plugins", s.handlePlugins)
	mux.HandleFunc("/api/plugins/toggle", s.handlePluginToggle)
	mux.HandleFunc("/api/plugins/scaffold", s.handlePluginScaffold)
	mux.HandleFunc("/api/automations", s.handleAutomations)
	mux.HandleFunc("/api/automations/update", s.handleAutomationUpdate)
	mux.HandleFunc("/api/automations/delete", s.handleAutomationDelete)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" || r.URL.Path == "/index.html" {
			ok := false
			if q := r.URL.Query().Get("t"); q != "" && tokenEqual(q, s.token) {
				http.SetCookie(w, sessionCookie(s.token))
				ok = true
			} else if consumeOnceNonce(r.URL.Query().Get("n")) {
				http.SetCookie(w, sessionCookie(s.token))
				ok = true
			}
			if s.hasSessionCookie(r) {
				ok = true
			}
			if !ok {
				http.Error(w, "Buka URL lengkap dari terminal (mengandung ?t=token sesi).", http.StatusForbidden)
				return
			}
			page, _ := indexHTML()
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			_, _ = w.Write(page)
			return
		}
		fileServer.ServeHTTP(w, r)
	})
	srv := &http.Server{
		Addr:              addr,
		Handler:           s.securityMiddleware(mux),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	fmt.Printf("%s %s\n", bold(cyan("cfcode web")), Version)
	if os.Getenv("CFCODE_DESKTOP") != "1" {
		fmt.Printf("buka: %s\n", cyan(webURL(addr)))
	} else {
		fmt.Printf("buka: %s\n", cyan("http://"+addr+"/"))
	}
	fmt.Printf("%s\n", dim(fmt.Sprintf("model: %s  base: %s  (Ctrl+C untuk berhenti)", cfg.Model, cfg.BaseURL)))
	if os.Getenv("CFCODE_DESKTOP") == "1" {
		// Desktop spawn dengan stdin pipe: EOF = proses induk (Electron) mati.
		// Tanpa ini server lokal jadi yatim saat main process crash/di-kill.
		go func() {
			_, _ = io.Copy(io.Discard, os.Stdin)
			os.Exit(0)
		}()
	}
	return srv.Serve(ln)
}
