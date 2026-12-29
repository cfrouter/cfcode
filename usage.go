package main

// Pemakaian & kuota key CFrouter produksi: memakai API yang sama dengan portal
// dashboard (https://cfrouter.com/usage/api/all + header X-Api-Key). Hanya
// untuk key produksi cfrouter.com; key lain mendapat available=false.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	usageDefaultURL = "https://cfrouter.com/usage/api/all"
	usageCacheTTL   = 60 * time.Second
)

// flexInt / flexFloat: portal mengirim angka sebagai float (mis. 1560085027.0),
// string, atau integer. Parse semuanya tanpa gagal (dibulatkan ke int64).
type flexInt int64

func (f *flexInt) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "" || s == "null" {
		*f = 0
		return nil
	}
	if strings.HasPrefix(s, "\"") {
		var str string
		if err := json.Unmarshal(b, &str); err != nil {
			return err
		}
		s = strings.TrimSpace(str)
		if s == "" {
			*f = 0
			return nil
		}
	}
	if i, err := strconv.ParseInt(s, 10, 64); err == nil {
		*f = flexInt(i)
		return nil
	}
	n, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return fmt.Errorf("angka tidak valid: %s", s)
	}
	*f = flexInt(int64(math.Round(n)))
	return nil
}

type flexFloat float64

func (f *flexFloat) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "" || s == "null" {
		*f = 0
		return nil
	}
	if strings.HasPrefix(s, "\"") {
		var str string
		if err := json.Unmarshal(b, &str); err != nil {
			return err
		}
		s = strings.TrimSpace(str)
		if s == "" {
			*f = 0
			return nil
		}
	}
	n, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return fmt.Errorf("angka tidak valid: %s", s)
	}
	*f = flexFloat(n)
	return nil
}

type usageWindow struct {
	Requests flexInt   `json:"requests"`
	Tokens   flexInt   `json:"tokens"`
	Cost     flexFloat `json:"cost"`
}

type usageQuotaStep struct {
	At     string  `json:"at"`
	Amount flexInt `json:"amount"`
}

type usageQuota struct {
	Unlimited   bool             `json:"unlimited"`
	Used        flexInt          `json:"used"`
	Quota       flexInt          `json:"quota"`
	Remaining   flexInt          `json:"remaining"`
	Pct         flexFloat        `json:"pct"`
	Window      bool             `json:"window"`
	WindowHours flexInt          `json:"window_hours,omitempty"`
	ResetAt     string           `json:"reset_at,omitempty"`
	FullAt      string           `json:"full_at,omitempty"`
	Steps       []usageQuotaStep `json:"steps,omitempty"`
	// Nama field alternatif dari portal.
	RemainingTokens flexInt `json:"remaining_tokens,omitempty"`
}

type usageModel struct {
	Model       string    `json:"model"`
	Requests    flexInt   `json:"requests"`
	TokensIn    flexInt   `json:"tokens_in,omitempty"`
	TokensOut   flexInt   `json:"tokens_out,omitempty"`
	TokensTotal flexInt   `json:"tokens_total"`
	Cost        flexFloat `json:"cost"`
	Last        string    `json:"last,omitempty"`
}

type usageSummary struct {
	Requests     flexInt      `json:"requests"`
	OK           flexInt      `json:"ok"`
	Errors       flexInt      `json:"errors"`
	Today        usageWindow  `json:"today"`
	Last7d       usageWindow  `json:"last_7d"`
	TokensIn     flexInt      `json:"tokens_in"`
	TokensOut    flexInt      `json:"tokens_out"`
	TokensCached flexInt      `json:"tokens_cached"`
	TokensTotal  flexInt      `json:"tokens_total"`
	Quota        *usageQuota  `json:"quota"`
	Models       []usageModel `json:"models"`
}

type usageInfo struct {
	Available    bool         `json:"available"`
	Blocked      bool         `json:"blocked,omitempty"`
	Reason       string       `json:"reason,omitempty"`
	KeyMasked    string       `json:"key_masked,omitempty"`
	KeyName      string       `json:"key_name,omitempty"`
	Requests     flexInt      `json:"requests"`
	OK           flexInt      `json:"ok"`
	Errors       flexInt      `json:"errors"`
	Today        usageWindow  `json:"today"`
	Last7d       usageWindow  `json:"last_7d"`
	TokensIn     flexInt      `json:"tokens_in"`
	TokensOut    flexInt      `json:"tokens_out"`
	TokensCached flexInt      `json:"tokens_cached"`
	TokensTotal  flexInt      `json:"tokens_total"`
	Quota        *usageQuota  `json:"quota,omitempty"`
	Models       []usageModel `json:"models,omitempty"`
	FetchedAt    string       `json:"fetched_at,omitempty"`
	Source       string       `json:"source,omitempty"`
}

func usageURL() string {
	if v := strings.TrimSpace(os.Getenv("CFCODE_USAGE_URL")); v != "" {
		return v
	}
	return usageDefaultURL
}

// validateUsageURL: endpoint pemakaian wajib https; http hanya untuk loopback
// (test/self-host lokal). Mencegah API key terkirim plaintext ke host lain.
func validateUsageURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return errors.New("URL pemakaian tidak valid")
	}
	if u.Scheme == "https" {
		return nil
	}
	if u.Scheme == "http" {
		h := strings.ToLower(u.Hostname())
		if h == "localhost" {
			return nil
		}
		if ip := net.ParseIP(h); ip != nil && ip.IsLoopback() {
			return nil
		}
	}
	return errors.New("URL pemakaian harus https (http hanya untuk loopback)")
}

// usageSupportedForKey: console pemakaian hanya untuk key produksi cfrouter.com.
// CFCODE_USAGE_URL (mis. untuk test/self-host) melewati pemeriksaan host.
func usageSupportedForKey(cfg Config) bool {
	if strings.TrimSpace(os.Getenv("CFCODE_USAGE_URL")) != "" {
		return true
	}
	u, err := url.Parse(cfg.BaseURL)
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Hostname()) {
	case "api.cfrouter.com", "cfrouter.com", "www.cfrouter.com":
		return true
	}
	return false
}

func usageKeyHash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:8])
}

func maskUsageKey(k string) string {
	k = strings.TrimSpace(k)
	if len(k) <= 10 {
		return "•••"
	}
	return k[:6] + "…" + k[len(k)-4:]
}

func normalizeQuota(q *usageQuota) *usageQuota {
	if q == nil {
		return nil
	}
	if q.Remaining == 0 && q.RemainingTokens > 0 {
		q.Remaining = q.RemainingTokens
	}
	if q.Remaining == 0 && q.Quota > q.Used {
		q.Remaining = q.Quota - q.Used
	}
	return q
}

func normalizeModels(models []usageModel) []usageModel {
	for i := range models {
		if models[i].TokensTotal == 0 {
			models[i].TokensTotal = models[i].TokensIn + models[i].TokensOut
		}
	}
	return models
}

// parseUsagePayload menerima respons portal produksi: {me:{...},
// summary:{...}, models:[...]}. Objek summary langsung (top-level) juga
// diterima untuk kompatibilitas.
func parseUsagePayload(b []byte) (usageInfo, error) {
	var env struct {
		Summary *usageSummary `json:"summary"`
		Me      struct {
			KeyMasked string `json:"key_masked"`
			Name      string `json:"name"`
		} `json:"me"`
		Models    []usageModel `json:"models"`
		FetchedAt string       `json:"fetched_at"`
		KeyMasked string       `json:"key_masked"`
		KeyName   string       `json:"key_name"`
	}
	if err := json.Unmarshal(b, &env); err != nil {
		return usageInfo{}, fmt.Errorf("respons pemakaian tidak valid: %v", err)
	}
	s := env.Summary
	if s == nil {
		var direct usageSummary
		if err := json.Unmarshal(b, &direct); err != nil {
			return usageInfo{}, fmt.Errorf("respons pemakaian tidak valid: %v", err)
		}
		s = &direct
	}
	models := env.Models
	if len(models) == 0 {
		models = s.Models
	}
	keyMasked := env.KeyMasked
	if keyMasked == "" {
		keyMasked = env.Me.KeyMasked
	}
	keyName := env.KeyName
	if keyName == "" {
		keyName = env.Me.Name
	}
	return usageInfo{
		Available:    true,
		KeyMasked:    keyMasked,
		KeyName:      keyName,
		Requests:     s.Requests,
		OK:           s.OK,
		Errors:       s.Errors,
		Today:        s.Today,
		Last7d:       s.Last7d,
		TokensIn:     s.TokensIn,
		TokensOut:    s.TokensOut,
		TokensCached: s.TokensCached,
		TokensTotal:  s.TokensTotal,
		Quota:        normalizeQuota(s.Quota),
		Models:       normalizeModels(models),
		FetchedAt:    env.FetchedAt,
	}, nil
}

var usageCache struct {
	mu    sync.Mutex
	hash  string
	at    time.Time
	entry *usageInfo
}

func resetUsageCache() {
	usageCache.mu.Lock()
	usageCache.entry = nil
	usageCache.hash = ""
	usageCache.mu.Unlock()
}

// fetchUsage mengambil pemakaian key (cache 60 dtk kecuali fresh). Tidak pernah
// mencatat/menulis API key ke log.
func fetchUsage(ctx context.Context, cfg Config, fresh bool) usageInfo {
	if strings.TrimSpace(cfg.APIKey) == "" {
		return usageInfo{Available: false, Reason: "API key belum diatur"}
	}
	if !usageSupportedForKey(cfg) {
		return usageInfo{Available: false, Reason: "Pemakaian hanya tersedia untuk key produksi cfrouter.com"}
	}
	h := usageKeyHash(cfg.APIKey)
	if !fresh {
		usageCache.mu.Lock()
		if usageCache.entry != nil && usageCache.hash == h && time.Since(usageCache.at) < usageCacheTTL {
			out := *usageCache.entry
			usageCache.mu.Unlock()
			return out
		}
		usageCache.mu.Unlock()
	}
	info := fetchUsageUncached(ctx, cfg)
	if info.Available {
		cp := info
		usageCache.mu.Lock()
		usageCache.hash = h
		usageCache.at = time.Now()
		usageCache.entry = &cp
		usageCache.mu.Unlock()
	}
	return info
}

func fetchUsageUncached(ctx context.Context, cfg Config) usageInfo {
	u := usageURL()
	if err := validateUsageURL(u); err != nil {
		return usageInfo{Available: false, Reason: err.Error()}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return usageInfo{Available: false, Reason: "URL pemakaian tidak valid"}
	}
	req.Header.Set("X-Api-Key", cfg.APIKey)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "cfcode/"+Version)
	client := &http.Client{
		Timeout: 15 * time.Second,
		// Redirect ditolak: header kustom X-Api-Key tidak di-strip Go saat
		// redirect lintas-host (berbeda dengan Authorization), jadi API key
		// bisa bocor ke host lain kalau redirect diikuti.
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return errors.New("redirect portal ditolak (API key tidak boleh berpindah host)")
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return usageInfo{Available: false, Reason: "permintaan pemakaian dibatalkan"}
		}
		return usageInfo{Available: false, Reason: "gagal menghubungi portal: " + redactSecrets(err.Error())}
	}
	defer resp.Body.Close()
	body, rerr := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode == http.StatusUnauthorized {
		return usageInfo{Available: false, Reason: "key tidak dikenali portal produksi cfrouter.com"}
	}
	if resp.StatusCode == http.StatusForbidden {
		// Portal membalas 403 (key nonaktif/kuota habis) dengan code + quota;
		// tampilkan quota kalau ada supaya bar tetap terlihat.
		var blocked struct {
			Code  string      `json:"code"`
			Error string      `json:"error"`
			Quota *usageQuota `json:"quota"`
		}
		_ = json.Unmarshal(body, &blocked)
		msg := blocked.Error
		if msg == "" {
			msg = blocked.Code
		}
		if msg == "" {
			msg = "akses key dibatasi portal"
		}
		msg = redactSecrets(msg)
		q := normalizeQuota(blocked.Quota)
		if q != nil && (q.Quota > 0 || q.Used > 0 || q.Unlimited) {
			return usageInfo{
				Available: true,
				Blocked:   true,
				Reason:    msg,
				Quota:     q,
				KeyMasked: maskUsageKey(cfg.APIKey),
				FetchedAt: time.Now().UTC().Format(time.RFC3339),
				Source:    "cfrouter.com/usage/api/all",
			}
		}
		return usageInfo{Available: false, Reason: msg}
	}
	if resp.StatusCode >= 400 {
		return usageInfo{Available: false, Reason: fmt.Sprintf("portal mengembalikan HTTP %d", resp.StatusCode)}
	}
	if rerr != nil && len(body) == 0 {
		return usageInfo{Available: false, Reason: "gagal membaca respons portal"}
	}
	info, err := parseUsagePayload(body)
	if err != nil {
		return usageInfo{Available: false, Reason: redactSecrets(err.Error())}
	}
	if info.KeyMasked == "" {
		info.KeyMasked = maskUsageKey(cfg.APIKey)
	}
	if info.FetchedAt == "" {
		info.FetchedAt = time.Now().UTC().Format(time.RFC3339)
	}
	info.Source = "cfrouter.com/usage/api/all"
	return info
}
