package main

// Dukungan menjalankan cfcode di Android lewat Termux.
//
// Masalah: binary cfcode dibangun dengan CGO_ENABLED=0, jadi net package
// memakai pure Go resolver yang membaca /etc/resolv.conf. Android tidak punya
// /etc/resolv.conf sehingga Go jatuh ke 127.0.0.1:53/[::1]:53 dan semua
// lookup gagal. Selain itu CA root Termux ada di $PREFIX/etc/tls/cert.pem
// (bukan /etc/ssl/certs/ca-certificates.crt), dan Android tidak selalu punya
// `bash` di PATH.
//
// Solusi di file ini:
//   - DNS: bicara ke /dev/socket/dnsproxyd (resnsend, Android 10+) — mekanisme
//     yang sama dengan bionic getaddrinfo, tanpa root & tanpa cgo. Kalau daemon
//     tidak tersedia / menolak perintah, fallback ke nameserver di
//     $PREFIX/etc/resolv.conf (paket resolv-conf Termux).
//   - CA: set SSL_CERT_FILE ke $PREFIX/etc/tls/cert.pem bila ada, atau
//     SSL_CERT_DIR ke /system/etc/security/cacerts.
//   - Shell: shellBinary() di tools.go memilih bash, fallback sh.

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const androidDnsProxySocket = "/dev/socket/dnsproxyd"

// Variabel (bisa di-override test).
var (
	androidDnsProxyPath   = androidDnsProxySocket
	resolvConfServersFunc = resolvConfServers
)

// dnsproxydUnsupported = true setelah daemon menjawab "500 Command not
// recognized" (Android 9 atau lebih lama) agar lookup berikutnya langsung
// fallback ke resolv.conf.
var dnsproxydUnsupported atomic.Bool

func runningOnAndroid() bool {
	if runtime.GOOS == "android" {
		return true
	}
	if _, err := os.Stat("/system/bin/linker64"); err == nil {
		return true
	}
	if _, err := os.Stat("/dev/__properties__"); err == nil {
		return true
	}
	for _, kv := range []string{"TERMUX_VERSION", "ANDROID_ROOT", "ANDROID_DATA"} {
		if os.Getenv(kv) != "" {
			return true
		}
	}
	return false
}

func init() {
	androidSetup()
}

// androidSetup memasang resolver, CA cert, dan TMPDIR saat berjalan di
// Android/Termux. Di OS lain tidak melakukan apa-apa.
func androidSetup() {
	if !runningOnAndroid() {
		return
	}
	setupAndroidCerts()
	if os.Getenv("TMPDIR") == "" {
		if p := os.Getenv("PREFIX"); p != "" {
			if fi, err := os.Stat(filepath.Join(p, "tmp")); err == nil && fi.IsDir() {
				_ = os.Setenv("TMPDIR", filepath.Join(p, "tmp"))
			}
		}
	}
	if hasSystemResolvConf() {
		return
	}
	net.DefaultResolver.PreferGo = true
	net.DefaultResolver.Dial = androidResolverDial
}

// hasSystemResolvConf = /etc/resolv.conf ada dan berisi (resolver Go bisa
// membaca konfigurasi sendiri, tidak perlu hook).
func hasSystemResolvConf() bool {
	fi, err := os.Stat("/etc/resolv.conf")
	return err == nil && fi.Mode().IsRegular() && fi.Size() > 0
}

// setupAndroidCerts memilih CA root yang tersedia di Android/Termux.
func setupAndroidCerts() {
	if os.Getenv("SSL_CERT_FILE") != "" || os.Getenv("SSL_CERT_DIR") != "" {
		return
	}
	var files []string
	if p := os.Getenv("PREFIX"); p != "" {
		files = append(files, filepath.Join(p, "etc", "tls", "cert.pem"))
	}
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		files = append(files,
			filepath.Join(h, ".termux", "usr", "etc", "tls", "cert.pem"),
			filepath.Join(h, "..", "usr", "etc", "tls", "cert.pem"),
		)
	}
	files = append(files, "/etc/ssl/cert.pem", "/etc/ssl/certs/ca-certificates.crt")
	for _, f := range files {
		if fi, err := os.Stat(f); err == nil && fi.Mode().IsRegular() && fi.Size() > 0 {
			_ = os.Setenv("SSL_CERT_FILE", f)
			return
		}
	}
	dirs := []string{"/system/etc/security/cacerts"}
	if p := os.Getenv("PREFIX"); p != "" {
		dirs = append(dirs, filepath.Join(p, "etc", "tls", "certs"))
	}
	for _, d := range dirs {
		if fi, err := os.Stat(d); err == nil && fi.IsDir() {
			_ = os.Setenv("SSL_CERT_DIR", d)
			return
		}
	}
}

// parseResolvNameservers mengambil daftar nameserver (host:53) dari file
// resolv.conf gaya libc. Baris komentar, opsi lain, dan IP tidak valid
// diabaikan.
func parseResolvNameservers(content string) []string {
	var out []string
	seen := map[string]bool{}
	for _, line := range strings.Split(content, "\n") {
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		if i := strings.IndexByte(line, ';'); i >= 0 {
			line = line[:i]
		}
		f := strings.Fields(line)
		if len(f) < 2 || f[0] != "nameserver" {
			continue
		}
		ip := net.ParseIP(f[1])
		if ip == nil {
			continue
		}
		addr := net.JoinHostPort(ip.String(), "53")
		if !seen[addr] {
			seen[addr] = true
			out = append(out, addr)
		}
	}
	return out
}

func readResolvConf(path string) []string {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return parseResolvNameservers(string(b))
}

// resolvConfServers membaca nameserver dari $PREFIX/etc/resolv.conf (Termux)
// lalu /etc/resolv.conf.
func resolvConfServers() []string {
	var paths []string
	if p := os.Getenv("PREFIX"); p != "" {
		paths = append(paths, filepath.Join(p, "etc", "resolv.conf"))
	}
	paths = append(paths, "/etc/resolv.conf")
	for _, p := range paths {
		if sv := readResolvConf(p); len(sv) > 0 {
			return sv
		}
	}
	return nil
}

func dnsproxydAvailable() bool {
	if dnsproxydUnsupported.Load() {
		return false
	}
	c, err := net.DialTimeout("unix", androidDnsProxyPath, 2*time.Second)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

// androidResolverDial dipakai net.DefaultResolver.Dial: abaikan alamat
// default (127.0.0.1:53/[::1]:53), teruskan query ke dnsproxyd atau ke
// nameserver resolv.conf Termux.
func androidResolverDial(ctx context.Context, network, address string) (net.Conn, error) {
	if dnsproxydAvailable() {
		return &dnsproxydConn{ctx: ctx, network: network}, nil
	}
	servers := resolvConfServersFunc()
	if len(servers) == 0 {
		if network == "udp" || network == "tcp" {
			var d net.Dialer
			return d.DialContext(ctx, network, address)
		}
		return nil, errors.New("tidak ada nameserver: /etc/resolv.conf tidak ada, dnsproxyd tidak tersedia, dan $PREFIX/etc/resolv.conf kosong (install paket resolv-conf)")
	}
	var d net.Dialer
	return d.DialContext(ctx, network, servers[0])
}

var errDnsproxydUnknown = errors.New("dnsproxyd tidak mengenali perintah resnsend (Android 9 atau lebih lama)")

// dnsproxydConn mengimplementasikan net.Conn dengan framing TCP-style
// (2 byte panjang big-endian + pesan DNS) di sisi Go, dan resnsend ke
// dnsproxyd di sisi Android.
type dnsproxydConn struct {
	ctx      context.Context
	network  string
	mu       sync.Mutex
	deadline time.Time
	wbuf     []byte
	rbuf     []byte
	closed   bool
}

func (c *dnsproxydConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return 0, errors.New("dnsproxyd: koneksi ditutup")
	}
	c.wbuf = append(c.wbuf, p...)
	return len(p), nil
}

func (c *dnsproxydConn) Read(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return 0, errors.New("dnsproxyd: koneksi ditutup")
	}
	if len(c.rbuf) == 0 {
		if err := c.roundTripLocked(); err != nil {
			return 0, err
		}
	}
	n := copy(p, c.rbuf)
	c.rbuf = c.rbuf[n:]
	return n, nil
}

func (c *dnsproxydConn) roundTripLocked() error {
	if len(c.wbuf) < 2 {
		return errors.New("dnsproxyd: query belum lengkap")
	}
	msgLen := int(c.wbuf[0])<<8 | int(c.wbuf[1])
	if len(c.wbuf) < 2+msgLen {
		return errors.New("dnsproxyd: query belum lengkap")
	}
	msg := append([]byte(nil), c.wbuf[2:2+msgLen]...)

	ctx := c.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	var cancel context.CancelFunc
	if !c.deadline.IsZero() {
		ctx, cancel = context.WithDeadline(ctx, c.deadline)
		defer cancel()
	}

	ans, err := queryDnsproxydResNSend(ctx, androidDnsProxyPath, msg)
	if err != nil {
		// Fallback ke nameserver resolv.conf bila dnsproxyd tidak bisa dipakai.
		if ans2, err2 := queryResolvConfFallback(ctx, c.network, msg); err2 == nil {
			ans, err = ans2, nil
		} else if errors.Is(err, errDnsproxydUnknown) {
			err = fmt.Errorf("%v; fallback resolv.conf gagal: %v", err, err2)
		}
	}
	if err != nil {
		return err
	}
	c.wbuf = c.wbuf[2+msgLen:]
	c.rbuf = append([]byte{byte(len(ans) >> 8), byte(len(ans))}, ans...)
	return nil
}

func (c *dnsproxydConn) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	return nil
}

func (c *dnsproxydConn) SetDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.deadline = t
	return nil
}

func (c *dnsproxydConn) SetReadDeadline(t time.Time) error  { return c.SetDeadline(t) }
func (c *dnsproxydConn) SetWriteDeadline(t time.Time) error { return nil }

func (c *dnsproxydConn) LocalAddr() net.Addr  { return dnsproxydAddr{} }
func (c *dnsproxydConn) RemoteAddr() net.Addr { return dnsproxydAddr{} }

type dnsproxydAddr struct{}

func (dnsproxydAddr) Network() string { return "dnsproxyd" }
func (dnsproxydAddr) String() string  { return "dnsproxyd" }

// queryDnsproxydResNSend mengirim query DNS mentah ke dnsproxyd lewat
// perintah "resnsend <netId> <flags> <base64 query>" dan mengembalikan
// jawaban DNS mentah.
func queryDnsproxydResNSend(ctx context.Context, sockPath string, msg []byte) ([]byte, error) {
	cmd := "resnsend 0 0 " + base64.StdEncoding.EncodeToString(msg)
	if len(cmd)+1 > 1024 {
		return nil, errors.New("dnsproxyd: perintah terlalu panjang")
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", sockPath)
	if err != nil {
		return nil, fmt.Errorf("dnsproxyd: %w", err)
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	if _, err := conn.Write([]byte(cmd + "\x00")); err != nil {
		return nil, fmt.Errorf("dnsproxyd: %w", err)
	}
	var head [4]byte
	if _, err := io.ReadFull(conn, head[:]); err != nil {
		return nil, fmt.Errorf("dnsproxyd: membaca hasil: %w", err)
	}
	if head[0] >= '0' && head[0] <= '9' {
		rest, _ := io.ReadAll(io.LimitReader(conn, 256))
		text := strings.TrimRight(string(head[:])+string(rest), "\x00")
		if strings.HasPrefix(text, "500 Command not recognized") {
			dnsproxydUnsupported.Store(true)
			return nil, errDnsproxydUnknown
		}
		return nil, fmt.Errorf("dnsproxyd: %q", text)
	}
	if res := int32(binary.BigEndian.Uint32(head[:])); res < 0 {
		return nil, fmt.Errorf("dnsproxyd error %d", res)
	}
	var lb [4]byte
	if _, err := io.ReadFull(conn, lb[:]); err != nil {
		return nil, fmt.Errorf("dnsproxyd: membaca panjang jawaban: %w", err)
	}
	ansLen := int32(binary.BigEndian.Uint32(lb[:]))
	if ansLen < 0 || ansLen > 64<<10 {
		return nil, fmt.Errorf("dnsproxyd: panjang jawaban aneh %d", ansLen)
	}
	ans := make([]byte, ansLen)
	if _, err := io.ReadFull(conn, ans); err != nil {
		return nil, fmt.Errorf("dnsproxyd: membaca jawaban: %w", err)
	}
	return ans, nil
}

// queryResolvConfFallback mengirim query langsung ke nameserver pertama dari
// resolv.conf (UDP untuk network "udp", TCP untuk "tcp").
func queryResolvConfFallback(ctx context.Context, network string, msg []byte) ([]byte, error) {
	servers := resolvConfServersFunc()
	if len(servers) == 0 {
		return nil, errors.New("tidak ada nameserver di resolv.conf")
	}
	server := servers[0]
	var d net.Dialer
	if network == "tcp" {
		conn, err := d.DialContext(ctx, "tcp", server)
		if err != nil {
			return nil, err
		}
		defer conn.Close()
		if dl, ok := ctx.Deadline(); ok {
			_ = conn.SetDeadline(dl)
		}
		buf := make([]byte, 2+len(msg))
		buf[0] = byte(len(msg) >> 8)
		buf[1] = byte(len(msg))
		copy(buf[2:], msg)
		if _, err := conn.Write(buf); err != nil {
			return nil, err
		}
		var lb [2]byte
		if _, err := io.ReadFull(conn, lb[:]); err != nil {
			return nil, err
		}
		n := int(lb[0])<<8 | int(lb[1])
		ans := make([]byte, n)
		if _, err := io.ReadFull(conn, ans); err != nil {
			return nil, err
		}
		return ans, nil
	}
	conn, err := d.DialContext(ctx, "udp", server)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	if _, err := conn.Write(msg); err != nil {
		return nil, err
	}
	buf := make([]byte, 4096)
	n, err := conn.Read(buf)
	if err != nil {
		return nil, err
	}
	return buf[:n], nil
}
