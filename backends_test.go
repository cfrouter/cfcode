package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestBackendWriterSplitsLines(t *testing.T) {
	var out strings.Builder
	var got []string
	bw := &backendWriter{out: &out, emit: func(kind string, data map[string]any) {
		if kind == "delta" {
			got = append(got, data["text"].(string))
		}
	}}
	// Potongan di tengah baris + CRLF + baris tanpa newline di akhir.
	for _, part := range []string{"sa", "tu\r\ndu", "a\n", "tiga"} {
		if _, err := bw.Write([]byte(part)); err != nil {
			t.Fatal(err)
		}
	}
	if len(got) != 2 || got[0] != "satu\n" || got[1] != "dua\n" {
		t.Fatalf("delta sebelum flush = %q", got)
	}
	bw.flush()
	if len(got) != 3 || got[2] != "tiga\n" {
		t.Fatalf("flush tidak mengeluarkan sisa baris: %q", got)
	}
	if out.String() != "satu\ndua\ntiga\n" {
		t.Fatalf("out = %q", out.String())
	}
}

// Backend yang keluar cepat tidak boleh kehilangan output (regresi Wait/pipa).
func TestRunBackendFastOutputNotLost(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("skrip #!/bin/sh tidak tersedia di Windows")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "pi")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho \"baris satu\"\necho \"baris dua\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", t.TempDir())
	for i := 0; i < 25; i++ {
		text, err := runBackend(context.Background(), defaultConfig(), "pi", "halo", nil)
		if err != nil {
			t.Fatalf("iterasi %d: %v", i, err)
		}
		if !strings.Contains(text, "baris satu") || !strings.Contains(text, "baris dua") {
			t.Fatalf("iterasi %d: output hilang: %q", i, text)
		}
	}
}

// Binary yang `--version`-nya menggantung tidak boleh membuat /api/backends
// menunggu 3 detik di setiap panggilan: hasil gagal ikut di-cache.
func TestBackendVersionCachesFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("skrip #!/bin/sh tidak tersedia di Windows")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "pi-hang")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexec sleep 10\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	backendVersionCache.Delete(script)
	t0 := time.Now()
	if v := backendVersion(script); v != "" {
		t.Fatalf("versi harus kosong, dapat %q", v)
	}
	if first := time.Since(t0); first < 2*time.Second {
		t.Fatalf("panggilan pertama harus menunggu timeout ~3s, dapat %v", first)
	}
	t1 := time.Now()
	if v := backendVersion(script); v != "" {
		t.Fatalf("versi cache harus kosong, dapat %q", v)
	}
	if second := time.Since(t1); second > 200*time.Millisecond {
		t.Fatalf("panggilan kedua harus dari cache (<200ms), dapat %v", second)
	}
}

// Abort backend eksternal mengembalikan pesan "dibatalkan" (bukan context canceled).
func TestRunBackendAbortMessage(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("skrip #!/bin/sh tidak tersedia di Windows")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "pi")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho mulai\nsleep 20\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	start := time.Now()
	go func() {
		time.Sleep(300 * time.Millisecond)
		cancel()
	}()
	_, err := runBackend(ctx, defaultConfig(), "pi", "halo", nil)
	if err == nil || err.Error() != "dibatalkan" {
		t.Fatalf("error harus 'dibatalkan', dapat %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("abort terlalu lama: %v", d)
	}
}
