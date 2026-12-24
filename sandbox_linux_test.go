//go:build linux

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOpenBeneathRejectsSymlink(t *testing.T) {
	root := t.TempDir()
	out := t.TempDir()
	if err := os.WriteFile(filepath.Join(out, "rahasia.txt"), []byte("rahasia"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(out, "rahasia.txt"), filepath.Join(root, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := openReadBeneath(root, filepath.Join(root, "link.txt")); err == nil {
		t.Fatal("symlink harus ditolak openBeneath")
	}
	if err := os.Symlink(out, filepath.Join(root, "dirlink")); err != nil {
		t.Fatal(err)
	}
	if _, err := openReadBeneath(root, filepath.Join(root, "dirlink", "rahasia.txt")); err == nil {
		t.Fatal("path lewat symlink direktori harus ditolak")
	}
}

func TestAtomicWriteBeneathNoEscape(t *testing.T) {
	root := t.TempDir()
	out := t.TempDir()
	if err := os.Symlink(out, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := atomicWriteBeneath(root, filepath.Join(root, "escape", "jahat.txt"), []byte("x")); err == nil {
		t.Fatal("tulis lewat symlink keluar root harus gagal")
	}
	if _, err := os.Stat(filepath.Join(out, "jahat.txt")); err == nil {
		t.Fatal("file tidak boleh tergores di luar root")
	}
	if err := atomicWriteBeneath(root, filepath.Join(root, "baru", "dalam.txt"), []byte("halo")); err != nil {
		t.Fatalf("tulis file baru dalam root harus berhasil: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(root, "baru", "dalam.txt"))
	if err != nil || string(b) != "halo" {
		t.Fatalf("isi file salah: %v %q", err, string(b))
	}
}

func TestOpenBeneathAcceptsNormalPath(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "a", "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(root, "a", "b", "c.txt")
	if err := os.WriteFile(p, []byte("isi"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := openReadBeneath(root, p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	buf := make([]byte, 3)
	if _, err := f.Read(buf); err != nil || string(buf) != "isi" {
		t.Fatalf("baca salah: %v %q", err, string(buf))
	}
}
