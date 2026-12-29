package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSweepStalePiAgentDirs(t *testing.T) {
	base := t.TempDir()
	old := filepath.Join(base, "pi-agent-old")
	fresh := filepath.Join(base, "pi-agent-new")
	other := filepath.Join(base, "other-dir")
	for _, d := range []string{old, fresh, other} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "models.json"), []byte(`{"apiKey":"sk-x"}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	oldT := now.Add(-48 * time.Hour)
	if err := os.Chtimes(old, oldT, oldT); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(other, oldT, oldT); err != nil {
		t.Fatal(err)
	}

	removed := sweepStalePiAgentDirs(base, now, 24*time.Hour)
	if removed != 1 {
		t.Fatalf("harus 1 dihapus, dapat %d", removed)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("pi-agent lama harus terhapus")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatal("pi-agent baru tidak boleh terhapus")
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal("direktori non pi-agent tidak boleh disentuh")
	}
}

func TestClaimAutomationLockSanitizesID(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	now := time.Now()
	if !claimAutomationLock("../../evil", now) {
		t.Fatal("klaim lock harus sukses")
	}
	cfgDir := filepath.Join(home, ".cfcode")
	entries, err := os.ReadDir(cfgDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), "evil") {
			t.Fatalf("file lock bocor ke luar automations.locks: %s", e.Name())
		}
	}
	lockDir := filepath.Join(cfgDir, "automations.locks")
	le, err := os.ReadDir(lockDir)
	if err != nil || len(le) != 1 {
		t.Fatalf("lock file harus 1 di automations.locks: %v %v", err, le)
	}
	if !strings.HasPrefix(le[0].Name(), "evil-") {
		t.Fatalf("nama lock tak tersanitasi: %s", le[0].Name())
	}
}
