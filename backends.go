package main

// Backend eksternal (paralel): satu adapter per CLI agent yang terpasang di
// komputer user. Setiap adapter hanya bertugas menyiapkan perintah + env;
// eksekusi diatur di backends_run.go.

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type backendSpec struct {
	Name    string `json:"name"`    // id: pi
	Label   string `json:"label"`   // label UI
	Kind    string `json:"kind"`    // cli
	Bin     string `json:"bin"`     // binary untuk kind=cli
	Source  string `json:"source"`  // asal model untuk kind=api
	Note    string `json:"note"`    // catatan singkat
	Install string `json:"install"` // cara memasang kalau belum ada
	Enabled bool   `json:"enabled"`
}

type backendStatus struct {
	backendSpec
	Available bool   `json:"available"`
	Path      string `json:"path,omitempty"`
	Version   string `json:"version,omitempty"`
}

// backendDefaults adalah daftar backend yang dikenal cfcode.
func backendDefaults() []backendSpec {
	return []backendSpec{
		{
			Name: "pi", Label: "Pi", Kind: "cli", Bin: "pi",
			Note:    "Agent CLI eksternal (kalau terpasang)",
			Install: "curl -fsSL https://pi.dev/install.sh | sh",
		},
	}
}

func findBinary(name string) string {
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	// lokasi umum yang tidak selalu ada di PATH app desktop
	home, _ := os.UserHomeDir()
	if home != "" {
		candidates := []string{
			filepath.Join(home, ".local", "bin", name),
			filepath.Join(home, "bin", name),
			filepath.Join(home, ".npm-global", "bin", name),
			filepath.Join(home, ".bun", "bin", name),
			filepath.Join(home, ".volta", "bin", name),
		}
		for _, c := range candidates {
			if st, err := os.Stat(c); err == nil && !st.IsDir() {
				return c
			}
		}
	}
	return ""
}

type backendVersionEntry struct {
	version string
	at      time.Time
}

var (
	backendVersionCache sync.Map // path -> backendVersionEntry
	backendVersionTTL   = 5 * time.Minute
)

// backendVersion mengambil versi singkat dari binary (timeout 3 detik, di-cache
// termasuk hasil gagal — binary yang `--version`-nya hang tidak boleh membuat
// /api/backends menunggu 3 detik di setiap panggilan).
func backendVersion(bin string) string {
	if e, ok := backendVersionCache.Load(bin); ok {
		if ent, ok := e.(backendVersionEntry); ok && time.Since(ent.at) < backendVersionTTL {
			return ent.version
		}
	}
	v := ""
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--version")
	cmd.Env = childEnv("NO_COLOR=1")
	cmd.WaitDelay = time.Second
	if out, err := cmd.Output(); err == nil {
		v = strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
		if len(v) > 60 {
			v = v[:60]
		}
	}
	backendVersionCache.Store(bin, backendVersionEntry{version: v, at: time.Now()})
	return v
}

// detectBackends mengembalikan status semua backend (available bila binary ada).
func detectBackends() []backendStatus {
	var out []backendStatus
	for _, spec := range backendDefaults() {
		spec.Enabled = true
		st := backendStatus{backendSpec: spec}
		if spec.Kind == "cli" {
			st.Path = findBinary(spec.Bin)
			st.Available = st.Path != ""
			if st.Available {
				st.Version = backendVersion(st.Path)
			}
		}
		out = append(out, st)
	}
	return out
}
