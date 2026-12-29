package main

// Eksekusi backend eksternal sebagai proses paralel: output di-stream ke
// emitter SSE yang sama dengan agent internal.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// backendWriter mengubah aliran stdout/stderr proses menjadi baris yang
// dialirkan ke emitter (dan disimpan terbatas di out). Dipakai sebagai
// cmd.Stdout/cmd.Stderr supaya os/exec tidak menutup pipe lebih awal.
type backendWriter struct {
	mu   sync.Mutex
	line []byte
	out  *strings.Builder
	emit Emitter
}

func (w *backendWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.line = append(w.line, p...)
	for {
		i := bytes.IndexByte(w.line, '\n')
		if i < 0 {
			break
		}
		s := strings.TrimRight(string(w.line[:i]), "\r")
		w.line = w.line[i+1:]
		w.emitLine(s)
	}
	// Baris tunggal tanpa newline tidak boleh tumbuh tanpa batas.
	const maxLine = 1 << 20
	if len(w.line) > maxLine {
		s := string(w.line[:maxLine])
		w.line = append(w.line[:0], w.line[maxLine:]...)
		w.emitLine(s)
	}
	return len(p), nil
}

func (w *backendWriter) emitLine(line string) {
	if w.out.Len() < 200<<10 {
		w.out.WriteString(line)
		w.out.WriteByte('\n')
	}
	if w.emit != nil && strings.TrimSpace(line) != "" {
		w.emit("delta", map[string]any{"text": line + "\n"})
	}
}

func (w *backendWriter) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.line) > 0 {
		s := string(w.line)
		w.line = nil
		w.emitLine(s)
	}
}

func (w *backendWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.out.String()
}

// runBackend menjalankan backend CLI dengan prompt dan mengalirkan output.
// name: pi. Mengembalikan exit code dan error.
func runBackend(ctx context.Context, cfg Config, name, prompt string, emit Emitter) (string, error) {
	spec := backendSpec{}
	for _, s := range backendDefaults() {
		if s.Name == name {
			spec = s
		}
	}
	if spec.Name == "" {
		return "", fmt.Errorf("backend tidak dikenal: %s", name)
	}
	bin := findBinary(spec.Bin)
	if bin == "" {
		return "", fmt.Errorf("%s belum terpasang. Cara memasang: %s", spec.Label, spec.Install)
	}

	workdir := workspaceRoot()
	env := childEnv()

	var cmd *exec.Cmd
	switch name {
	case "pi":
		// Pi: provider custom via models.json di agent dir sementara (dihapus setelah selesai).
		_ = sweepStalePiAgentDirs(piAgentBaseDir(), time.Now(), 24*time.Hour)
		agentDir, cleanup, err := piAgentDir(cfg)
		if err != nil {
			return "", err
		}
		defer cleanup()
		env = append(env, "PI_CODING_AGENT_DIR="+agentDir)
		args := []string{"--model", "cfrouter/" + cfg.Model, "-p", prompt}
		cmd = exec.CommandContext(ctx, bin, args...)
	default:
		return "", fmt.Errorf("backend %s belum didukung", name)
	}
	cmd.Dir = workdir
	cmd.Env = env
	cmd.Cancel = func() error {
		killProcessTree(cmd)
		return nil
	}
	cmd.WaitDelay = 5 * time.Second
	// stdin harus kosong (bukan pipe terbuka): CLI membaca stdin bila tidak TTY.
	devNull, _ := os.Open(os.DevNull)
	defer devNull.Close()
	cmd.Stdin = devNull
	prepareCommand(cmd)

	// JANGAN pakai StdoutPipe/StderrPipe lalu cmd.Wait(): os/exec menutup pipe
	// begitu proses keluar, jadi output proses yang cepat bisa hilang senyap
	// sebelum sempat dibaca (docs: "incorrect to call Wait before all reads
	// from the pipe have completed"). Cukup beri io.Writer: os/exec membuat
	// copy goroutine sendiri dan Wait menunggu sampai selesai (WaitDelay tetap
	// membatasi cucu proses yang memegang pipe).
	var out strings.Builder
	bw := &backendWriter{out: &out, emit: emit}
	cmd.Stdout = bw
	cmd.Stderr = bw
	if err := cmd.Start(); err != nil {
		return "", err
	}
	waitErr := cmd.Wait()
	bw.flush()
	text := bw.String()
	if ctx.Err() != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return text, errors.New("timeout")
		}
		return text, errors.New("dibatalkan")
	}
	if waitErr != nil {
		return text, fmt.Errorf("%s keluar dengan error: %v", spec.Label, waitErr)
	}
	return text, nil
}

func piAgentBaseDir() string {
	if d, err := userConfigDir(); err == nil {
		return filepath.Join(d, "tmp")
	}
	return os.TempDir()
}

// sweepStalePiAgentDirs menghapus sisa direktori pi-agent-* (berisi models.json
// dengan API key) yang lebih tua dari maxAge — mis. sisa crash/kill -9.
func sweepStalePiAgentDirs(base string, now time.Time, maxAge time.Duration) int {
	entries, err := os.ReadDir(base)
	if err != nil {
		return 0
	}
	removed := 0
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), "pi-agent-") {
			continue
		}
		info, ierr := e.Info()
		if ierr != nil || now.Sub(info.ModTime()) < maxAge {
			continue
		}
		if os.RemoveAll(filepath.Join(base, e.Name())) == nil {
			removed++
		}
	}
	return removed
}

// piAgentDir menyiapkan direktori agent Pi sementara berisi models.json
// (provider CFrouter). cleanup menghapus direktori + API key setelah proses selesai.
func piAgentDir(cfg Config) (string, func(), error) {
	base := piAgentBaseDir()
	_ = os.MkdirAll(base, 0o700)
	dir, err := os.MkdirTemp(base, "pi-agent-")
	if err != nil {
		return "", nil, fmt.Errorf("gagal membuat direktori agent Pi: %w", err)
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	payload := map[string]any{
		"providers": map[string]any{
			"cfrouter": map[string]any{
				"baseUrl": cfg.BaseURL,
				"api":     "openai-completions",
				"apiKey":  cfg.APIKey,
				"models":  []map[string]any{{"id": cfg.Model}},
			},
		},
	}
	models, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		cleanup()
		return "", nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "models.json"), models, 0o600); err != nil {
		cleanup()
		return "", nil, fmt.Errorf("gagal menulis config Pi: %w", err)
	}
	return dir, cleanup, nil
}

// backendTimeout: batas waktu satu sub-agent eksternal.
const backendTimeout = 15 * time.Minute
