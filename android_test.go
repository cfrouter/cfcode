package main

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// buildDNSAnswer membuat jawaban DNS wire-format untuk satu query: ID sama,
// QR=1, RA=1, salin question, lalu tambah A/AAAA untuk tiap alamat.
func buildDNSAnswer(query []byte, addrs []netip.Addr) []byte {
	if len(query) < 12 {
		return nil
	}
	hdr := make([]byte, 12)
	copy(hdr, query[:12])
	hdr[2] = 0x80 | (query[2] & 0x01) // QR=1, pertahankan RD
	hdr[3] = 0x80                     // RA=1
	qd := binary.BigEndian.Uint16(query[4:6])
	// cari akhir question section
	off := 12
	for i := 0; i < int(qd); i++ {
		for off < len(query) && query[off] != 0 {
			off += int(query[off]) + 1
		}
		off += 5 // nul + qtype + qclass
	}
	if off > len(query) {
		return nil
	}
	question := query[12:off]
	binary.BigEndian.PutUint16(hdr[4:6], qd)
	binary.BigEndian.PutUint16(hdr[6:8], uint16(len(addrs)))
	out := append([]byte{}, hdr...)
	out = append(out, question...)
	for _, a := range addrs {
		out = append(out, 0xC0, 0x0C) // pointer ke nama di question
		if a.Is4() {
			out = append(out, 0x00, 0x01, 0x00, 0x01) // type A, class IN
			out = append(out, 0, 0, 0, 60)            // ttl 60
			out = append(out, 0x00, 0x04)
			out = append(out, a.AsSlice()...)
		} else {
			out = append(out, 0x00, 0x1c, 0x00, 0x01)
			out = append(out, 0, 0, 0, 60)
			out = append(out, 0x00, 0x10)
			out = append(out, a.AsSlice()...)
		}
	}
	return out
}

// startFakeDnsproxyd menjalankan server unix socket yang meniru dnsproxyd
// (perintah resnsend). Mengembalikan path socket dan jumlah perintah yang
// dilayani. answer mengembalikan alamat untuk nama yang diminta.
func startFakeDnsproxyd(t *testing.T, answer func(name string) []netip.Addr) (string, *atomic.Int32) {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "dnsproxyd")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	var served atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				buf := make([]byte, 1024)
				n, err := c.Read(buf)
				if err != nil {
					return
				}
				cmd := string(buf[:n])
				nul := strings.IndexByte(cmd, 0)
				if nul < 0 {
					return
				}
				f := strings.Fields(cmd[:nul])
				if len(f) != 4 || f[0] != "resnsend" {
					_, _ = c.Write([]byte("500 Command not recognized\x00"))
					return
				}
				query, err := base64.StdEncoding.DecodeString(f[3])
				if err != nil {
					return
				}
				name := dnsQueryName(query)
				served.Add(1)
				ans := buildDNSAnswer(query, answer(name))
				var be [4]byte
				binary.BigEndian.PutUint32(be[:], 0)
				_, _ = c.Write(be[:])
				binary.BigEndian.PutUint32(be[:], uint32(len(ans)))
				_, _ = c.Write(be[:])
				_, _ = c.Write(ans)
			}()
		}
	}()
	return sock, &served
}

func dnsQueryName(query []byte) string {
	off := 12
	var parts []string
	for off < len(query) && query[off] != 0 {
		l := int(query[off])
		if off+1+l > len(query) {
			break
		}
		parts = append(parts, string(query[off+1:off+1+l]))
		off += l + 1
	}
	return strings.Join(parts, ".")
}

func TestParseResolvNameservers(t *testing.T) {
	in := "# komentar\nnameserver 8.8.8.8\n; lain\nnameserver 8.8.4.4 # trailing\nsearch lan\nnameserver not-an-ip\nnameserver 8.8.8.8\ndomain x\n"
	got := parseResolvNameservers(in)
	want := []string{"8.8.8.8:53", "8.8.4.4:53"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("parseResolvNameservers = %v; want %v", got, want)
	}
	if got := parseResolvNameservers(""); len(got) != 0 {
		t.Fatalf("parseResolvNameservers(\"\") = %v; want kosong", got)
	}
}

func TestResolvConfServersPrefersPrefix(t *testing.T) {
	prefix := t.TempDir()
	etc := filepath.Join(prefix, "etc")
	if err := os.MkdirAll(etc, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(etc, "resolv.conf"), []byte("nameserver 9.9.9.9\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PREFIX", prefix)
	got := resolvConfServers()
	if len(got) == 0 || got[0] != "9.9.9.9:53" {
		t.Fatalf("resolvConfServers = %v; want [9.9.9.9:53 ...]", got)
	}
}

func TestDnsproxydResNSendQuery(t *testing.T) {
	sock, served := startFakeDnsproxyd(t, func(name string) []netip.Addr {
		if name == "example.com" {
			return []netip.Addr{netip.MustParseAddr("1.2.3.4"), netip.MustParseAddr("::6")}
		}
		return nil
	})
	old := androidDnsProxyPath
	androidDnsProxyPath = sock
	t.Cleanup(func() { androidDnsProxyPath = old })

	query := buildDNSQuestion(t, "example.com")
	ans, err := queryDnsproxydResNSend(context.Background(), sock, query)
	if err != nil {
		t.Fatal(err)
	}
	if served.Load() != 1 {
		t.Fatalf("daemon dilayani %d; want 1", served.Load())
	}
	if len(ans) < 12 {
		t.Fatalf("jawaban terlalu pendek: %d byte", len(ans))
	}
	if binary.BigEndian.Uint16(ans[0:2]) != binary.BigEndian.Uint16(query[0:2]) {
		t.Fatal("ID jawaban tidak sama dengan query")
	}
}

func TestDnsproxydLegacyFallsBackUnsupported(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "dnsproxyd")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				buf := make([]byte, 1024)
				_, _ = c.Read(buf)
				_, _ = c.Write([]byte("500 Command not recognized\x00"))
			}()
		}
	}()
	dnsproxydUnsupported.Store(false)
	t.Cleanup(func() { dnsproxydUnsupported.Store(false) })

	_, err = queryDnsproxydResNSend(context.Background(), sock, buildDNSQuestion(t, "example.com"))
	if !errors.Is(err, errDnsproxydUnknown) {
		t.Fatalf("err = %v; want errDnsproxydUnknown", err)
	}
	if !dnsproxydUnsupported.Load() {
		t.Fatal("dnsproxydUnsupported tidak di-set setelah 500")
	}
}

// TestAndroidResolverUsesDnsproxyd: net.Resolver dengan Dial=androidResolverDial
// menyelesaikan nama lewat dnsproxyd tiruan, termasuk saat query berulang.
func TestAndroidResolverUsesDnsproxyd(t *testing.T) {
	sock, served := startFakeDnsproxyd(t, func(name string) []netip.Addr {
		switch name {
		case "example.com":
			return []netip.Addr{netip.MustParseAddr("1.2.3.4"), netip.MustParseAddr("::6")}
		case "v4only.example":
			return []netip.Addr{netip.MustParseAddr("10.0.0.1")}
		}
		return nil
	})
	oldPath := androidDnsProxyPath
	androidDnsProxyPath = sock
	t.Cleanup(func() { androidDnsProxyPath = oldPath })
	dnsproxydUnsupported.Store(false)
	t.Cleanup(func() { dnsproxydUnsupported.Store(false) })

	r := &net.Resolver{PreferGo: true, Dial: androidResolverDial}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	addrs, err := r.LookupNetIP(ctx, "ip", "example.com.")
	if err != nil {
		t.Fatal(err)
	}
	want4 := netip.MustParseAddr("1.2.3.4")
	want6 := netip.MustParseAddr("::6")
	found4, found6 := false, false
	for _, a := range addrs {
		if a == want4 {
			found4 = true
		}
		if a == want6 {
			found6 = true
		}
	}
	if !found4 || !found6 {
		t.Fatalf("LookupNetIP = %v; want %v dan %v", addrs, want4, want6)
	}
	if served.Load() == 0 {
		t.Fatal("dnsproxyd tidak dipanggil")
	}

	// NXDOMAIN (daemon menjawab kosong) harus jadi error not-found, bukan crash.
	if _, err := r.LookupNetIP(ctx, "ip", "nope.example."); err == nil {
		t.Fatal("LookupNetIP(nope.example) sukses; want error")
	}
}

// TestAndroidResolverFallbackResolvConf: kalau dnsproxyd tidak bisa dipakai
// (mis. Android lama), resolver memakai nameserver dari resolv.conf Termux.
func TestAndroidResolverFallbackResolvConf(t *testing.T) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	go func() {
		buf := make([]byte, 2048)
		for {
			n, addr, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			q := append([]byte(nil), buf[:n]...)
			ans := buildDNSAnswer(q, []netip.Addr{netip.MustParseAddr("5.6.7.8")})
			_, _ = pc.WriteTo(ans, addr)
		}
	}()
	oldPath := androidDnsProxyPath
	oldServers := resolvConfServersFunc
	androidDnsProxyPath = filepath.Join(t.TempDir(), "tidak-ada-socket")
	resolvConfServersFunc = func() []string { return []string{pc.LocalAddr().String()} }
	dnsproxydUnsupported.Store(false)
	t.Cleanup(func() {
		androidDnsProxyPath = oldPath
		resolvConfServersFunc = oldServers
		dnsproxydUnsupported.Store(false)
	})

	r := &net.Resolver{PreferGo: true, Dial: androidResolverDial}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	addrs, err := r.LookupNetIP(ctx, "ip4", "contoh.test.")
	if err != nil {
		t.Fatal(err)
	}
	if len(addrs) != 1 || addrs[0] != netip.MustParseAddr("5.6.7.8") {
		t.Fatalf("LookupNetIP = %v; want [5.6.7.8]", addrs)
	}
}

func TestAndroidCertSetup(t *testing.T) {
	prefix := t.TempDir()
	tlsDir := filepath.Join(prefix, "etc", "tls")
	if err := os.MkdirAll(tlsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cert := filepath.Join(tlsDir, "cert.pem")
	if err := os.WriteFile(cert, []byte("-----BEGIN CERTIFICATE-----\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PREFIX", prefix)
	t.Setenv("SSL_CERT_FILE", "")
	t.Setenv("SSL_CERT_DIR", "")
	// t.Setenv dengan "" tetap ter-set; hapus dulu supaya kondisi awalnya kosong.
	os.Unsetenv("SSL_CERT_FILE")
	os.Unsetenv("SSL_CERT_DIR")
	setupAndroidCerts()
	if got := os.Getenv("SSL_CERT_FILE"); got != cert {
		t.Fatalf("SSL_CERT_FILE = %q; want %q", got, cert)
	}
	// Tidak menimpa kalau sudah di-set user.
	t.Setenv("SSL_CERT_FILE", "/custom/ca.pem")
	setupAndroidCerts()
	if got := os.Getenv("SSL_CERT_FILE"); got != "/custom/ca.pem" {
		t.Fatalf("SSL_CERT_FILE ditimpa jadi %q", got)
	}
}

func TestShellBinaryFallbackSh(t *testing.T) {
	binDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(binDir, "sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir)
	if got := shellBinary(); got != filepath.Join(binDir, "sh") {
		t.Fatalf("shellBinary() = %q; want sh di %s", got, binDir)
	}
	if err := os.WriteFile(filepath.Join(binDir, "bash"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := shellBinary(); got != filepath.Join(binDir, "bash") {
		t.Fatalf("shellBinary() = %q; want bash", got)
	}
}

func TestRunningOnAndroidDetection(t *testing.T) {
	if runningOnAndroid() {
		t.Skip("host ini dianggap Android")
	}
	t.Setenv("TERMUX_VERSION", "0.118.0")
	if !runningOnAndroid() {
		t.Fatal("TERMUX_VERSION di-set tapi runningOnAndroid() false")
	}
}

// buildDNSQuestion membuat query DNS untuk nama (tipe A) tanpa dependensi modul luar.
func buildDNSQuestion(t *testing.T, name string) []byte {
	t.Helper()
	q := []byte{0x12, 0x34, 0x01, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00}
	for _, label := range strings.Split(strings.TrimSuffix(name, "."), ".") {
		if label == "" {
			continue
		}
		q = append(q, byte(len(label)))
		q = append(q, label...)
	}
	q = append(q, 0x00, 0x00, 0x01, 0x00, 0x01)
	return q
}

// pastikan io dipakai (untuk kompatibilitas build tag masa depan)
var _ = io.EOF
