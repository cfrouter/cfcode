package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDoctorHealthy(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	ws := t.TempDir()
	old, _ := os.Getwd()
	_ = os.Chdir(ws)
	defer os.Chdir(old)

	cfg := defaultConfig()
	cfg.APIKey = "sk-test-1234567890123456"
	if err := saveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	checks := collectDoctorChecks(cfg)
	report, ok := doctorReport(checks)
	if !ok {
		t.Fatalf("report seharusnya ok:\n%s", report)
	}
	if !strings.Contains(report, "OK          config") {
		t.Fatalf("baris config hilang:\n%s", report)
	}
}

func TestDoctorDetectsProblems(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	cfg := defaultConfig()
	cfg.BaseURL = "http://evil.example.com/v1" // tidak valid (http non-loopback)
	cfg.Model = ""
	checks := collectDoctorChecks(cfg)
	_, ok := doctorReport(checks)
	if ok {
		t.Fatal("base_url invalid + model kosong harus membuat report gagal")
	}
	byName := map[string]doctorCheck{}
	for _, c := range checks {
		byName[c.Name] = c
	}
	if byName["base_url"].Status != "gagal" {
		t.Fatalf("base_url: %+v", byName["base_url"])
	}
	if byName["model"].Status != "gagal" {
		t.Fatalf("model: %+v", byName["model"])
	}
}

func TestDoctorDetectsBrokenAutomationsAndSessions(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	p, err := automationPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("{rusak"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir, err := sessionDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "session-20261226-000000-abc.json"), []byte("{bukan json"), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := defaultConfig()
	cfg.APIKey = "sk-test-1234567890123456"
	checks := collectDoctorChecks(cfg)
	byName := map[string]doctorCheck{}
	for _, c := range checks {
		byName[c.Name] = c
	}
	if byName["automations"].Status != "gagal" {
		t.Fatalf("automations rusak harus gagal: %+v", byName["automations"])
	}
	if byName["sesi"].Status != "peringatan" {
		t.Fatalf("sesi rusak harus peringatan: %+v", byName["sesi"])
	}
}

func TestDoctorLargeSessionFlaggedCorrupt(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir, err := sessionDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "session-20261226-000001-big.json")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(33 << 20); err != nil {
		f.Close()
		t.Skipf("truncate tidak didukung: %v", err)
	}
	_ = f.Close()

	cfg := defaultConfig()
	cfg.APIKey = "sk-test-1234567890123456"
	checks := collectDoctorChecks(cfg)
	for _, c := range checks {
		if c.Name == "sesi" && c.Status == "peringatan" && strings.Contains(c.Detail, "rusak") {
			return
		}
	}
	t.Fatalf("sesi >32MB harus ditandai rusak: %+v", checks)
}
