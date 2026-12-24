package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestFetchUsageParsesPortalPayload(t *testing.T) {
	var gotKey, gotPath string
	var calls int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&calls, 1)
		gotKey = r.Header.Get("X-Api-Key")
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
		  "summary": {
		    "requests": 12, "ok": 11, "errors": 1,
		    "today": {"requests": 3, "tokens": 1200, "cost": 0.5},
		    "last_7d": {"requests": 12, "tokens": 9000, "cost": 2.25},
		    "tokens_in": 5000, "tokens_out": 3000, "tokens_cached": 1000, "tokens_total": 9000,
		    "quota": {"unlimited": false, "used": 4000, "quota": 10000, "remaining": 6000, "pct": 40,
		              "window": true, "window_hours": 5, "reset_at": "2026-12-27T00:00:00Z"},
		    "models": [{"model": "gpt-6-sol", "requests": 4, "tokens_total": 4000, "cost": 1.5, "last": "2026-12-26T01:00:00Z"}]
		  },
		  "key_masked": "sk-abc…wxyz",
		  "fetched_at": "2026-12-26T02:00:00Z"
		}`))
	}))
	defer srv.Close()
	t.Setenv("CFCODE_USAGE_URL", srv.URL)
	resetUsageCache()

	cfg := defaultConfig()
	cfg.BaseURL = "https://api.cfrouter.com/v1"
	cfg.APIKey = "sk-test-1234567890abcdef"
	info := fetchUsage(context.Background(), cfg, true)
	if !info.Available {
		t.Fatalf("harus available: %+v", info)
	}
	if gotKey != cfg.APIKey {
		t.Fatalf("X-Api-Key tidak dikirim dengan benar")
	}
	if gotPath != "/" {
		t.Fatalf("path salah: %s", gotPath)
	}
	if info.Requests != 12 || info.Errors != 1 || info.Today.Tokens != 1200 || info.TokensTotal != 9000 {
		t.Fatalf("angka salah: %+v", info)
	}
	if info.Quota == nil || info.Quota.Quota != 10000 || info.Quota.Used != 4000 || info.Quota.Pct != 40 || info.Quota.WindowHours != 5 {
		t.Fatalf("quota salah: %+v", info.Quota)
	}
	if len(info.Models) != 1 || info.Models[0].Model != "gpt-6-sol" {
		t.Fatalf("models salah: %+v", info.Models)
	}
	if info.KeyMasked != "sk-abc…wxyz" || info.FetchedAt == "" {
		t.Fatalf("metadata salah: %+v", info)
	}

	// Cache: panggilan kedua tanpa fresh tidak menembak server lagi.
	if in2 := fetchUsage(context.Background(), cfg, false); !in2.Available {
		t.Fatal("cache harus available")
	}
	if atomic.LoadInt64(&calls) != 1 {
		t.Fatalf("cache gagal, calls=%d", calls)
	}
	_ = fetchUsage(context.Background(), cfg, true)
	if atomic.LoadInt64(&calls) != 2 {
		t.Fatalf("fresh=1 harus menembak ulang, calls=%d", calls)
	}
}

func TestFetchUsagePortalRealShape(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{
		  "me": {"key_masked": "sk-abc…wxyz", "name": "Produksi"},
		  "summary": {
		    "requests": 2, "ok": 2, "errors": 0,
		    "tokens_in": 100, "tokens_out": 50, "tokens_cached": 20, "tokens_total": 170,
		    "quota": {"unlimited": false, "used": 900, "quota": 1000, "pct": 90, "window": false, "remaining_tokens": 100}
		  },
		  "models": [{"model": "m1", "requests": 1, "tokens_in": 60, "tokens_out": 40, "cost": 0.1}]
		}`))
	}))
	defer srv.Close()
	t.Setenv("CFCODE_USAGE_URL", srv.URL)
	resetUsageCache()
	cfg := defaultConfig()
	cfg.APIKey = "sk-test-1234567890abcdef"
	info := fetchUsage(context.Background(), cfg, true)
	if !info.Available || info.KeyMasked != "sk-abc…wxyz" || info.KeyName != "Produksi" {
		t.Fatalf("me tidak terparse: %+v", info)
	}
	if len(info.Models) != 1 || info.Models[0].TokensTotal != 100 {
		t.Fatalf("models top-level / token fallback salah: %+v", info.Models)
	}
	if info.Quota == nil || info.Quota.Remaining != 100 {
		t.Fatalf("remaining_tokens tidak terparse: %+v", info.Quota)
	}
}

func TestFetchUsage403BlockedWithQuota(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(403)
		_, _ = w.Write([]byte(`{"code":"quota_exhausted","error":"Kuota habis","quota":{"quota":1000,"used":1000,"pct":100,"remaining":0}}`))
	}))
	defer srv.Close()
	t.Setenv("CFCODE_USAGE_URL", srv.URL)
	resetUsageCache()
	cfg := defaultConfig()
	cfg.APIKey = "sk-test-1234567890abcdef"
	info := fetchUsage(context.Background(), cfg, true)
	if !info.Available || !info.Blocked || info.Quota == nil || info.Quota.Used != 1000 || info.Reason != "Kuota habis" {
		t.Fatalf("403 blocked salah: %+v", info)
	}
	// Key lain tetap 403 tanpa quota → available=false.
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(403)
		_, _ = w.Write([]byte(`{"code":"key_inactive","error":"Key nonaktif"}`))
	}))
	defer srv2.Close()
	t.Setenv("CFCODE_USAGE_URL", srv2.URL)
	resetUsageCache()
	info2 := fetchUsage(context.Background(), cfg, true)
	if info2.Available || info2.Blocked || !strings.Contains(info2.Reason, "Key nonaktif") {
		t.Fatalf("403 tanpa quota salah: %+v", info2)
	}
}

func TestFetchUsageFloatNumbers(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{
		  "summary": {
		    "requests": 3.0, "ok": 2.0, "errors": 1.0,
		    "tokens_in": 100.0, "tokens_out": 50.0, "tokens_cached": 20.0, "tokens_total": 170.0,
		    "today": {"requests": 1.0, "tokens": 2.0, "cost": 0.25},
		    "quota": {"unlimited": false, "used": 1560085027.0, "quota": 2000000000.0,
		              "remaining": 439915000.0, "pct": 78.0, "window": true, "window_hours": 24.0,
		              "steps": [{"at": "2026-12-26T00:00:00Z", "amount": 5.0}]}
		  }
		}`))
	}))
	defer srv.Close()
	t.Setenv("CFCODE_USAGE_URL", srv.URL)
	resetUsageCache()
	cfg := defaultConfig()
	cfg.APIKey = "sk-test-1234567890abcdef"
	info := fetchUsage(context.Background(), cfg, true)
	if !info.Available {
		t.Fatalf("angka float portal harus terparse: %+v", info)
	}
	if info.Quota == nil || int64(info.Quota.Used) != 1560085027 || int64(info.Quota.Quota) != 2000000000 {
		t.Fatalf("quota float salah: %+v", info.Quota)
	}
	if int64(info.Requests) != 3 || int64(info.TokensTotal) != 170 || float64(info.Quota.Pct) != 78 {
		t.Fatalf("angka float salah: %+v", info)
	}
}

func TestFetchUsageRejectedKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		_, _ = w.Write([]byte(`{"error":"API key tidak valid"}`))
	}))
	defer srv.Close()
	t.Setenv("CFCODE_USAGE_URL", srv.URL)
	resetUsageCache()
	cfg := defaultConfig()
	cfg.BaseURL = "https://api.cfrouter.com/v1"
	cfg.APIKey = "sk-test-1234567890abcdef"
	info := fetchUsage(context.Background(), cfg, true)
	if info.Available || !strings.Contains(info.Reason, "tidak dikenali") {
		t.Fatalf("401 harus available=false: %+v", info)
	}
}

func TestUsageSupportedOnlyProductionOrOverride(t *testing.T) {
	t.Setenv("CFCODE_USAGE_URL", "")
	prod := defaultConfig()
	if !usageSupportedForKey(prod) {
		t.Fatal("api.cfrouter.com harus didukung")
	}
	fun := defaultConfig()
	fun.BaseURL = "https://api.cfrouter.fun/v1"
	if usageSupportedForKey(fun) {
		t.Fatal(".fun tidak boleh didukung tanpa override")
	}
	t.Setenv("CFCODE_USAGE_URL", "http://127.0.0.1:9/usage")
	if !usageSupportedForKey(fun) {
		t.Fatal("override env harus mengizinkan host lain")
	}
}

func TestHandleUsageEndpoint(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"summary":{"quota":{"used":1,"quota":10,"remaining":9,"pct":10},"today":{"requests":1,"tokens":2,"cost":0}}}`))
	}))
	defer srv.Close()
	t.Setenv("CFCODE_USAGE_URL", srv.URL)
	resetUsageCache()
	s := &webServer{cfg: defaultConfig(), token: "tok_test_1234567890", allowedHosts: map[string]bool{"127.0.0.1:8717": true}, pending: map[string]*pendingApproval{}}
	s.cfg.APIKey = "sk-test-1234567890abcdef"
	mux := http.NewServeMux()
	mux.HandleFunc("/api/usage", s.handleUsage)
	h := s.securityMiddleware(mux)

	if w := reqWeb(h, "GET", "/api/usage", ""); w.Code != 200 {
		// reqWeb selalu menyertakan token; cek jalur tanpa token terpisah.
		t.Fatalf("dengan token harus 200, dapat %d", w.Code)
	}
	req := httptest.NewRequest("GET", "http://127.0.0.1:8717/api/usage", nil)
	req.Host = "127.0.0.1:8717"
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != 401 {
		t.Fatalf("tanpa token harus 401, dapat %d", rr.Code)
	}
	w := reqWeb(h, "GET", "/api/usage?fresh=1", "")
	if w.Code != 200 {
		t.Fatalf("dapat %d: %s", w.Code, w.Body.String())
	}
	var out usageInfo
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.Available || out.Quota == nil || out.Quota.Quota != 10 {
		t.Fatalf("respons salah: %s", w.Body.String())
	}
	if w := reqWeb(h, "POST", "/api/usage", `{}`); w.Code != 405 {
		t.Fatalf("POST harus 405, dapat %d", w.Code)
	}
}

func TestFetchUsageRejectsRedirect(t *testing.T) {
	var leaked int32
	b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "" {
			atomic.StoreInt32(&leaked, 1)
		}
		_, _ = w.Write([]byte(`{"summary":{"requests":1,"quota":{"quota":10,"used":1}}}`))
	}))
	defer b.Close()
	a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, b.URL+"/usage", http.StatusFound)
	}))
	defer a.Close()
	t.Setenv("CFCODE_USAGE_URL", a.URL)
	resetUsageCache()
	cfg := defaultConfig()
	cfg.APIKey = "sk-test-1234567890abcdef"
	info := fetchUsage(context.Background(), cfg, true)
	if atomic.LoadInt32(&leaked) == 1 {
		t.Fatal("X-Api-Key ikut terkirim ke host redirect")
	}
	if info.Available {
		t.Fatalf("redirect harus ditolak, bukan dianggap sukses: %+v", info)
	}
	if !strings.Contains(info.Reason, "redirect") {
		t.Fatalf("reason harus menyebut redirect: %q", info.Reason)
	}
}

func TestValidateUsageURL(t *testing.T) {
	good := []string{"https://cfrouter.com/usage/api/all", "http://127.0.0.1:9/u", "http://localhost:8080/u", "http://[::1]:9/u"}
	for _, u := range good {
		if err := validateUsageURL(u); err != nil {
			t.Fatalf("%q harus valid: %v", u, err)
		}
	}
	bad := []string{"http://example.com/u", "http://cfrouter.com/u", "ftp://x/u", "", "https:///u"}
	for _, u := range bad {
		if err := validateUsageURL(u); err == nil {
			t.Fatalf("%q harus ditolak", u)
		}
	}
}
