package main

import (
	"encoding/json"
	"fmt"
	"net"
	neturl "net/url"
	"os"
	"path/filepath"
	"strings"
)

type Config struct {
	BaseURL     string `json:"base_url"`
	APIKey      string `json:"api_key"`
	Model       string `json:"model"`
	AutoApprove bool   `json:"auto_approve"`
	MaxTurns    int    `json:"max_turns"`
	// FullAccess = izinkan tool menyentuh file di luar workspace (seluruh
	// komputer). Tool baca di luar workspace tetap minta izin.
	FullAccess bool `json:"full_access"`
	// ContextLimit = perkiraan batas token konteks sebelum auto-compaction.
	ContextLimit int `json:"context_limit,omitempty"`
}

func defaultConfig() Config {
	return Config{
		BaseURL:  "https://api.cfrouter.com/v1",
		Model:    "agnes-3.0-flash",
		MaxTurns: 200,
	}
}

// Batas aman max_turns (bisa diatur user di Pengaturan / config set).
const (
	maxTurnsLimit   = 1000
	minMaxTurns     = 1
	defaultMaxTurns = 200
)

// userConfigDir mengembalikan direktori config milik user. Gagal (error) bila
// home/config dir tidak diketahui — jangan pernah jatuh ke direktori kerja
// (API key bisa ikut ter-commit ke repo).
func userConfigDir() (string, error) {
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		return filepath.Join(h, ".cfcode"), nil
	}
	if d, err := os.UserConfigDir(); err == nil && d != "" {
		return filepath.Join(d, "cfcode"), nil
	}
	return "", fmt.Errorf("tidak bisa menentukan direktori home/config user (set HOME)")
}

func configPath() (string, error) {
	d, err := userConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "config.json"), nil
}

func sessionDir() (string, error) {
	d, err := userConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "sessions"), nil
}

// loadFileConfig membaca config.json tanpa overlay env.
func loadFileConfig() (Config, error) {
	cfg := defaultConfig()
	p, err := configPath()
	if err != nil {
		return cfg, err
	}
	b, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return cfg, err
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		// Selamatkan file rusak agar user tidak kehilangan key permanen, lalu
		// lanjut dengan default supaya `setup`/`config` tetap bisa dipakai.
		// Amankan file asli sebelum mengembalikan kontrol: ia mungkin berisi key.
		_ = os.Chmod(p, 0o600)
		backup := p + ".bak"
		_ = os.WriteFile(backup, b, 0o600)
		_ = os.Chmod(backup, 0o600)
		fmt.Fprintf(os.Stderr, "peringatan: config %s rusak (%v); disalin ke %s dan memakai default\n", p, err, backup)
		return defaultConfig(), nil
	}
	// Config berisi API key: paksa izin 0600 bila file ada dengan izin lebih luas.
	if fi, serr := os.Stat(p); serr == nil && fi.Mode().Perm()&0o077 != 0 {
		_ = os.Chmod(p, 0o600)
	}
	return normalizeConfig(cfg), nil
}

func normalizeConfig(cfg Config) Config {
	def := defaultConfig()
	if cfg.BaseURL == "" {
		cfg.BaseURL = def.BaseURL
	}
	if cfg.Model == "" {
		cfg.Model = def.Model
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	if cfg.MaxTurns <= 0 {
		cfg.MaxTurns = def.MaxTurns
	}
	if cfg.MaxTurns > maxTurnsLimit {
		cfg.MaxTurns = maxTurnsLimit
	}
	if cfg.ContextLimit <= 0 {
		cfg.ContextLimit = defaultContextLimit
	}
	if cfg.ContextLimit > maxContextLimit {
		cfg.ContextLimit = maxContextLimit
	}
	if cfg.ContextLimit < minContextLimit {
		cfg.ContextLimit = minContextLimit
	}
	return cfg
}

// Batas aman context_limit (token) supaya threshold 80% tidak overflow/salah hitung.
const (
	minContextLimit = 1000
	maxContextLimit = 10000000
)

// isEnvTrue: nilai env dianggap aktif bila "1" atau "true" (case-insensitive).
func isEnvTrue(v string) bool {
	return v == "1" || strings.EqualFold(v, "true")
}

// envConfigOverlay mengembalikan nilai config yang datang dari environment
// (overlay runtime). Nilai ini tidak boleh ikut tersimpan ke config.json saat
// user menyimpan pengaturan dari Web UI.
func envConfigOverlay() (baseURL, model, apiKey string, autoApprove, fullAccess bool) {
	return strings.TrimRight(os.Getenv("CFROUTER_BASE_URL"), "/"),
		os.Getenv("CFCODE_MODEL"),
		os.Getenv("CFROUTER_API_KEY"),
		isEnvTrue(os.Getenv("CFCODE_AUTO_APPROVE")),
		isEnvTrue(os.Getenv("CFCODE_FULL_ACCESS"))
}

// loadConfig = config file + overlay env (hanya untuk runtime; jangan dipakai
// sebagai sumber untuk saveConfig).
func loadConfig() Config {
	cfg, err := loadFileConfig()
	if err != nil && !os.IsNotExist(err) {
		fmt.Fprintln(os.Stderr, "peringatan:", err)
	}
	return applyConfigOverlay(cfg)
}

// applyConfigOverlay menimpa config dari file dengan nilai environment.
func applyConfigOverlay(cfg Config) Config {
	baseURL, model, apiKey, autoApprove, fullAccess := envConfigOverlay()
	if baseURL != "" {
		cfg.BaseURL = baseURL
	}
	if apiKey != "" {
		cfg.APIKey = apiKey
	}
	if model != "" {
		cfg.Model = model
	}
	if autoApprove {
		cfg.AutoApprove = true
	}
	if fullAccess {
		cfg.FullAccess = true
	}
	return normalizeConfig(cfg)
}

// saveConfig menulis config secara atomik (temp file di direktori yang sama,
// chmod 0600, fsync, rename) supaya tidak pernah menghasilkan JSON terpotong.
func saveConfig(cfg Config) error {
	p, err := configPath()
	if err != nil {
		return err
	}
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	_ = os.Chmod(dir, 0o700)
	b, err := json.MarshalIndent(normalizeConfig(cfg), "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	tmp, err := os.CreateTemp(dir, "config-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, p); err != nil {
		return err
	}
	// The temporary file was already chmodded to 0600; avoid a fallible
	// post-rename chmod that could report failure after the candidate is live.
	return nil
}

func sessionPath(name string) (string, error) {
	d, err := sessionDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, filepath.Base(name)), nil
}

// validateBaseURL: wajib http(s), tanpa userinfo, dan http hanya untuk host
// loopback (127.0.0.1/localhost/[::1]) supaya API key tidak terkirim plaintext
// ke host lain (mis. "http://127.0.0.1.evil.com").
func validateBaseURL(u string) error {
	if strings.TrimSpace(u) == "" {
		return fmt.Errorf("base URL kosong")
	}
	parsed, err := neturl.Parse(u)
	if err != nil || parsed.Host == "" {
		return fmt.Errorf("base URL tidak valid: %q", u)
	}
	if parsed.Hostname() == "" {
		return fmt.Errorf("base URL tidak valid: host kosong (%q)", u)
	}
	if parsed.User != nil {
		return fmt.Errorf("base URL tidak boleh berisi userinfo")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return fmt.Errorf("base URL tidak boleh berisi query atau fragment (contoh: https://api.cfrouter.com/v1)")
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("base URL harus http(s)://")
	}
	if scheme == "http" {
		host := strings.ToLower(parsed.Hostname())
		ok := host == "localhost"
		if !ok {
			if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
				ok = true
			}
		}
		if !ok {
			return fmt.Errorf("http:// hanya diizinkan untuk 127.0.0.1/localhost/[::1]; pakai https:// untuk host lain")
		}
	}
	return nil
}
