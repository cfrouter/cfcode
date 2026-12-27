package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadFileConfigCorruptFileAndBackupArePrivate(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := filepath.Join(home, ".cfcode")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(root, "config.json")
	const contents = `{"api_key":"sk-audit-canary",broken`
	if err := os.WriteFile(p, []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := loadFileConfig()
	if err != nil {
		t.Fatalf("loadFileConfig: %v", err)
	}
	if cfg.APIKey != "" {
		t.Fatalf("config rusak tidak memakai default: %+v", cfg)
	}
	for _, name := range []string{p, p + ".bak"} {
		st, err := os.Stat(name)
		if err != nil {
			t.Fatalf("stat %s: %v", name, err)
		}
		if got := st.Mode().Perm(); got != 0o600 {
			t.Errorf("mode %s = %04o, want 0600", name, got)
		}
	}
	backup, err := os.ReadFile(p + ".bak")
	if err != nil {
		t.Fatal(err)
	}
	if string(backup) != contents {
		t.Fatalf("backup tidak mempertahankan isi asli: %q", backup)
	}
}
