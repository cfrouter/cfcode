package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Dua proses `cfcode web` (dua jendela desktop) berbagi HOME: perubahan
// config.json dari proses lain harus terlihat tanpa restart.
func TestWebConfigReloadsExternalChange(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CFROUTER_API_KEY", "")
	t.Setenv("CFCODE_MODEL", "")
	t.Setenv("CFROUTER_BASE_URL", "")

	s := &webServer{cfg: defaultConfig(), token: "tok_test_1234567890", allowedHosts: map[string]bool{"127.0.0.1:8717": true}, pending: map[string]*pendingApproval{}}

	// Panggilan pertama: set baseline signature dari file saat ini.
	s.reloadConfigIfChanged()
	if s.cfg.Model != "agnes-3.0-flash" {
		t.Fatalf("model awal = %q", s.cfg.Model)
	}

	// Simulasikan proses lain menulis config.json.
	fileCfg, err := loadFileConfig()
	if err != nil {
		t.Fatal(err)
	}
	fileCfg.Model = "model-baru"
	if err := saveConfig(fileCfg); err != nil {
		t.Fatal(err)
	}

	// Lewati debounce 500ms.
	s.mu.Lock()
	s.cfgFileAt = time.Now().Add(-time.Second)
	s.mu.Unlock()
	s.reloadConfigIfChanged()

	if s.cfg.Model != "model-baru" {
		t.Fatalf("model setelah reload = %q, ingin model-baru", s.cfg.Model)
	}
}

func TestReloadConfigIgnoresUnchangedFile(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s := &webServer{cfg: defaultConfig()}
	s.reloadConfigIfChanged()
	first := s.cfg
	s.mu.Lock()
	s.cfgFileAt = time.Now().Add(-time.Second)
	s.mu.Unlock()
	s.reloadConfigIfChanged()
	if s.cfg.Model != first.Model {
		t.Fatalf("model berubah tanpa perubahan file: %q", s.cfg.Model)
	}
}

func TestReloadConfigKeepsEnvOverlay(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CFCODE_MODEL", "env-model")
	s := &webServer{cfg: applyConfigOverlay(defaultConfig())}
	s.reloadConfigIfChanged()
	fileCfg, _ := loadFileConfig()
	fileCfg.Model = "file-model"
	if err := saveConfig(fileCfg); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.cfgFileAt = time.Now().Add(-time.Second)
	s.mu.Unlock()
	s.reloadConfigIfChanged()
	if s.cfg.Model != "env-model" {
		t.Fatalf("model = %q, env overlay harus tetap env-model", s.cfg.Model)
	}
}

func TestWebConfigEndpointSeesExternalChange(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s := &webServer{cfg: defaultConfig(), token: "tok_test_1234567890", allowedHosts: map[string]bool{"127.0.0.1:8717": true}, pending: map[string]*pendingApproval{}}
	s.reloadConfigIfChanged()

	fileCfg, _ := loadFileConfig()
	fileCfg.Model = "dari-proses-lain"
	if err := saveConfig(fileCfg); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.cfgFileAt = time.Now().Add(-time.Second)
	s.mu.Unlock()

	req := httptest.NewRequest(http.MethodGet, "/api/config", nil)
	req.Host = "127.0.0.1:8717"
	req.Header.Set("X-Cfcode-Token", s.token)
	w := httptest.NewRecorder()
	s.reloadConfigIfChanged()
	s.handleConfig(w, req)
	if w.Code != 200 {
		t.Fatalf("status %d body %s", w.Code, w.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(w.Body.Bytes()), &body); err != nil {
		t.Fatal(err)
	}
	if body["model"] != "dari-proses-lain" {
		t.Fatalf("model = %v", body["model"])
	}
}

func TestCommitConfigUpdatesSignature(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	s := &webServer{cfg: defaultConfig(), token: "tok_test_1234567890", allowedHosts: map[string]bool{"127.0.0.1:8717": true}, pending: map[string]*pendingApproval{}}
	fileCfg, _ := loadFileConfig()
	cand := defaultConfig()
	cand.Model = "lokal-simpan"
	if err := s.commitConfig(cand, fileCfg, false, saveConfig); err != nil {
		t.Fatal(err)
	}
	// reload berikut tidak menganggap file berubah (signature sudah sinkron).
	s.mu.Lock()
	s.cfgFileAt = time.Now().Add(-time.Second)
	s.mu.Unlock()
	s.reloadConfigIfChanged()
	if s.cfg.Model != "lokal-simpan" {
		t.Fatalf("model = %q", s.cfg.Model)
	}
	if _, err := os.Stat(filepath.Join(home, ".cfcode", "config.json")); err != nil {
		t.Fatal(err)
	}
}
