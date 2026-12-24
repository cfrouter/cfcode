package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

func profileDir() string {
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		return filepath.Join(h, ".cfcode", "desktop-profile")
	}
	return filepath.Join(os.TempDir(), "cfcode-desktop-profile")
}

// launchAppWindow membuka web UI sebagai jendela aplikasi (mode --app) memakai
// browser berbasis Chromium yang tersedia. Mengembalikan cmd yang sedang jalan
// (bisa ditunggu sampai jendela ditutup) atau error kalau tidak ada browser.
func launchAppWindow(url string) (*exec.Cmd, error) {
	profile := profileDir()
	_ = os.MkdirAll(profile, 0o700)
	args := []string{
		"--app=" + url,
		"--user-data-dir=" + profile,
		"--window-size=1280,860",
		"--no-first-run",
		"--no-default-browser-check",
	}
	var candidates []string
	switch runtime.GOOS {
	case "windows":
		local := os.Getenv("LOCALAPPDATA")
		programFiles := os.Getenv("ProgramFiles")
		programFilesX86 := os.Getenv("ProgramFiles(x86)")
		for _, base := range []string{programFilesX86, programFiles, local} {
			if base == "" {
				continue
			}
			candidates = append(candidates,
				filepath.Join(base, "Microsoft", "Edge", "Application", "msedge.exe"),
				filepath.Join(base, "Google", "Chrome", "Application", "chrome.exe"),
				filepath.Join(base, "BraveSoftware", "Brave-Browser", "Application", "brave.exe"),
			)
		}
	case "darwin":
		candidates = []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
			"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
		}
	default:
		candidates = []string{"chromium", "chromium-browser", "google-chrome", "google-chrome-stable", "microsoft-edge", "brave-browser"}
	}
	var bin string
	for _, c := range candidates {
		if strings.ContainsRune(c, os.PathSeparator) {
			if st, err := os.Stat(c); err == nil && !st.IsDir() {
				bin = c
				break
			}
			continue
		}
		if p, err := exec.LookPath(c); err == nil {
			bin = p
			break
		}
	}
	if bin == "" {
		// fallback: buka di browser default
		if err := openDefaultBrowser(url); err != nil {
			return nil, err
		}
		return nil, nil
	}
	cmd := exec.Command(bin, args...)
	if err := cmd.Start(); err != nil {
		_ = openDefaultBrowser(url)
		return nil, err
	}
	return cmd, nil
}

func openDefaultBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("cmd", "/C", "start", "", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	return cmd.Start()
}

func portFree(addr string) bool {
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return false
	}
	_ = l.Close()
	return true
}

func pickAddr(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err == nil && port == "0" {
		// --port 0: minta port acak dari OS supaya URL jendela memakai port nyata.
		if l, lerr := net.Listen("tcp", net.JoinHostPort(host, "0")); lerr == nil {
			actual := l.Addr().String()
			_ = l.Close()
			return actual
		}
	}
	if portFree(addr) {
		return addr
	}
	if err != nil {
		host = "127.0.0.1"
	}
	for p := 8718; p < 8790; p++ {
		candidate := net.JoinHostPort(host, fmt.Sprintf("%d", p))
		if portFree(candidate) {
			return candidate
		}
	}
	return addr
}

// runDesktop starts the local web server and opens it inside an app window.
// It exits when the window is closed (browser child process ends).
func runDesktop(cfg Config, addr string) error {
	setFullAccess(cfg.FullAccess)
	// Jendela app memakai nonce sekali pakai (?n=), jadi jangan cetak URL token.
	_ = os.Setenv("CFCODE_DESKTOP", "1")
	addr = pickAddr(addr)
	token := ensureWebToken()
	// Nonce sekali pakai: token sesi tidak pernah masuk argv browser (ps/proc).
	nonce := randHex(16)
	setOnceNonce(nonce)
	url := "http://" + addr + "/?n=" + nonce
	errCh := make(chan error, 1)
	go func() { errCh <- serveWeb(cfg, addr) }()

	// tunggu server siap (wajib cocok token; jangan percaya layanan lokal lain)
	ready := false
	for i := 0; i < 100; i++ {
		select {
		case err := <-errCh:
			if err != nil {
				return err
			}
			return errors.New("server berhenti tak terduga")
		default:
		}
		req, _ := http.NewRequest("GET", "http://"+addr+"/api/config", nil)
		req.Header.Set("X-Cfcode-Token", token)
		client := &http.Client{Timeout: 800 * time.Millisecond}
		resp, err := client.Do(req)
		if err == nil {
			var meta struct {
				App string `json:"app"`
			}
			_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&meta)
			_ = resp.Body.Close()
			if resp.StatusCode == 200 && meta.App == "cfcode" {
				ready = true
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !ready {
		return errors.New("server lokal gagal dijalankan di " + addr)
	}

	cmd, err := launchAppWindow(url)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gagal membuka jendela aplikasi:", err)
	}
	if cmd != nil {
		started := time.Now()
		_ = cmd.Wait()
		if time.Since(started) < 3*time.Second {
			// Launcher keluar cepat = hand-off ke instance Chromium yang sudah
			// jalan; jangan matikan server di belakang jendela yang masih hidup.
			fmt.Println("jendela diteruskan ke instance yang sudah berjalan; server tetap hidup")
			fmt.Println("agar aplikasi tetap bisa dipakai dari Pengaturan.")
			return <-errCh
		}
		fmt.Println("jendela ditutup, keluar.")
		os.Exit(0)
	}
	// fallback: browser biasa — tetap jalan sampai Ctrl+C
	fmt.Println("cfcode berjalan di", url, "(Ctrl+C untuk berhenti)")
	return <-errCh
}
