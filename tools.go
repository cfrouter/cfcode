package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"
)

type toolSpec struct {
	name        string
	description string
	params      map[string]any
	readOnly    bool
	scriptPath  string // tool dari plugin: skrip yang dijalankan
	mcpServer   string // tool dari server MCP: nama server
	mcpTool     string // tool dari server MCP: nama tool asli
}

var toolRegistry = []toolSpec{
	{
		name:        "read_file",
		description: "Baca isi file teks di dalam workspace. Pakai offset/limit (baris, 1-indexed) untuk file besar.",
		readOnly:    true,
		params: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path":   map[string]any{"type": "string", "description": "Path file relatif terhadap workspace"},
				"offset": map[string]any{"type": "integer", "description": "Baris awal (1-indexed)"},
				"limit":  map[string]any{"type": "integer", "description": "Jumlah baris (default 400)"},
			},
			"required": []string{"path"},
		},
	},
	{
		name:        "list_dir",
		description: "Daftar isi direktori di dalam workspace (nama, tipe, ukuran).",
		readOnly:    true,
		params: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{"type": "string", "description": "Direktori relatif terhadap workspace, default direktori kerja"},
			},
		},
	},
	{
		name:        "grep",
		description: "Cari regex di file-file dalam workspace (maks 200 hasil).",
		readOnly:    true,
		params: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"pattern": map[string]any{"type": "string", "description": "Regex Go (RE2)"},
				"path":    map[string]any{"type": "string", "description": "Direktori/file awal di dalam workspace"},
				"glob":    map[string]any{"type": "string", "description": "Filter nama file, mis. *.go atau *.py"},
			},
			"required": []string{"pattern"},
		},
	},
	{
		name:        "fetch_url",
		description: "Ambil konten teks dari URL publik (GET, maks 100 KB). Butuh izin user; alamat lokal/privat diblokir.",
		params: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"url": map[string]any{"type": "string", "description": "URL http/https publik"},
			},
			"required": []string{"url"},
		},
	},
	{
		name:        "write_file",
		description: "Tulis / timpa file di dalam workspace (atomik; direktori induk dibuat otomatis).",
		params: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path":    map[string]any{"type": "string"},
				"content": map[string]any{"type": "string"},
			},
			"required": []string{"path", "content"},
		},
	},
	{
		name:        "edit_file",
		description: "Ganti kemunculan old_string dengan new_string di sebuah file workspace. old_string harus cocok persis.",
		params: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path":        map[string]any{"type": "string"},
				"old_string":  map[string]any{"type": "string"},
				"new_string":  map[string]any{"type": "string"},
				"replace_all": map[string]any{"type": "boolean"},
			},
			"required": []string{"path", "old_string", "new_string"},
		},
	},
	{
		name:        "run_command",
		description: "Jalankan perintah shell di direktori kerja workspace dan kembalikan output-nya.",
		params: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"command":   map[string]any{"type": "string", "description": "Perintah shell"},
				"timeout_s": map[string]any{"type": "integer", "description": "Timeout detik (default 120, maks 600)"},
			},
			"required": []string{"command"},
		},
	},
	{
		name:        "subagent",
		description: "Jalankan subagent cfcode dengan konteks terisolasi untuk tugas terpisah. type: scout|planner (read-only), worker (boleh ubah file), reviewer (read-only). Bisa dipanggil beberapa sekaligus dalam satu jawaban untuk bekerja paralel.",
		params: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"type":   map[string]any{"type": "string", "description": "Jenis subagent: scout, planner, worker, reviewer (default scout)"},
				"prompt": map[string]any{"type": "string", "description": "Instruksi lengkap & mandiri — subagent tidak melihat percakapan ini"},
				"model":  map[string]any{"type": "string", "description": "Opsional: model lain untuk subagent ini"},
			},
			"required": []string{"prompt"},
		},
	},
}

// allTools = tool bawaan + tool dari plugin aktif.
func allTools() []toolSpec {
	out := append([]toolSpec{}, toolRegistry...)
	out = append(out, pluginToolSpecs()...)
	out = append(out, mcpToolSpecs()...)
	return out
}

func toolSchemas() []map[string]any {
	tools := allTools()
	out := make([]map[string]any, 0, len(tools))
	for _, t := range tools {
		out = append(out, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        t.name,
				"description": t.description,
				"parameters":  t.params,
			},
		})
	}
	return out
}

func isReadOnlyTool(name string) bool {
	for _, t := range allTools() {
		if t.name == name {
			return t.readOnly
		}
	}
	return false
}

// ---- sandbox workspace -----------------------------------------------------

// fullAccess (diset dari config full_access / env CFCODE_FULL_ACCESS=1)
// mengizinkan tool menyentuh file di luar workspace — seluruh komputer.
var fullAccess atomic.Bool

func setFullAccess(v bool)    { fullAccess.Store(v) }
func fullAccessEnabled() bool { return fullAccess.Load() }

// planMode: mode rencana — agent hanya boleh memakai tool baca; tool yang
// mengubah file/menjalankan perintah diblokir (dipaksa di approver, bukan cuma
// di prompt).
var planMode atomic.Bool

func setPlanMode(v bool)    { planMode.Store(v) }
func planModeEnabled() bool { return planMode.Load() }

// workspaceRoot adalah direktori kerja proses cfcode; default semua path tool
// dibatasi di dalamnya (path absolut luar, ~, dan symlink keluar ditolak).
func workspaceRoot() string {
	wd, err := os.Getwd()
	if err != nil {
		// fail-closed: jangan pernah jatuh ke "/" (sandbox jadi seluruh disk).
		return filepath.Join(os.TempDir(), "cfcode-workspace")
	}
	if r, err := filepath.EvalSymlinks(wd); err == nil {
		return r
	}
	return wd
}

func withinRoot(root, p string) bool {
	if p == root {
		return true
	}
	sep := string(os.PathSeparator)
	return strings.HasPrefix(p, strings.TrimSuffix(root, sep)+sep)
}

// resolvePath memvalidasi path agar tetap di dalam workspace.
func resolvePath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", errors.New("path kosong")
	}
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, "~\\") {
		if !fullAccessEnabled() {
			return "", errors.New("path dengan ~ tidak diizinkan; aktifkan mode Akses penuh atau pakai path relatif di dalam workspace")
		}
		if h, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(h, strings.TrimPrefix(p, "~"))
		}
	}
	root := workspaceRoot()
	abs := p
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(root, p)
	}
	abs = filepath.Clean(abs)
	if !withinRoot(root, abs) && !fullAccessEnabled() {
		return "", fmt.Errorf("di luar workspace (%s); aktifkan mode Akses penuh di Pengaturan atau pakai path di dalam %s", abs, root)
	}
	// Resolve symlink per komponen: komponen yang sudah ada di-resolve, sisa
	// komponen yang belum ada ditambahkan setelahnya. Dengan begitu symlink di
	// tengah path (mis. ws/link/) tidak bisa membawa path keluar workspace.
	resolved, err := resolveExistingPrefix(abs)
	if err != nil {
		return "", err
	}
	if !withinRoot(root, resolved) && !fullAccessEnabled() {
		return "", fmt.Errorf("path keluar workspace lewat symlink (%s → %s)", p, resolved)
	}
	return resolved, nil
}

// resolveExistingPrefix me-resolve symlink pada komponen path yang sudah ada
// dan menambahkan sisa komponen yang belum ada di belakangnya.
func resolveExistingPrefix(abs string) (string, error) {
	var rest []string
	cur := abs
	for {
		if r, err := filepath.EvalSymlinks(cur); err == nil {
			if len(rest) == 0 {
				return r, nil
			}
			for i := len(rest) - 1; i >= 0; i-- {
				r = filepath.Join(r, rest[i])
			}
			return r, nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs, nil
		}
		rest = append(rest, filepath.Base(cur))
		cur = parent
	}
}

// readOutsideWorkspace melaporkan apakah tool baca menyentuh path di luar
// workspace saat mode Akses penuh aktif (perlu izin user).
func readOutsideWorkspace(name string, args map[string]any) bool {
	if !fullAccessEnabled() {
		return false
	}
	switch name {
	case "read_file", "list_dir", "grep":
		raw := argString(args, "path")
		if raw == "" {
			return false
		}
		rp, err := resolvePath(raw)
		if err != nil {
			return true
		}
		return !withinRoot(workspaceRoot(), rp)
	}
	return false
}

func argString(args map[string]any, key string) string {
	if v, ok := args[key]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

func argInt(args map[string]any, key string, def int) int {
	if v, ok := args[key]; ok {
		switch n := v.(type) {
		case float64:
			return int(n)
		case int:
			return n
		}
	}
	return def
}

func argBool(args map[string]any, key string) bool {
	if v, ok := args[key]; ok {
		if b, ok := v.(bool); ok {
			return b
		}
	}
	return false
}

const maxToolOutput = 30000

// openReadInRoot membuka file lewat openat chain (Linux) bila target berada di
// dalam workspace; full-access di luar workspace memakai os.OpenFile biasa.
func openReadInRoot(root, target string) (*os.File, error) {
	if withinRoot(root, target) {
		return openReadBeneath(root, target)
	}
	return os.OpenFile(target, os.O_RDONLY, 0)
}

func readFileInRootLimit(root, target string, limit int64) ([]byte, error) {
	if withinRoot(root, target) {
		f, err := openReadBeneath(root, target)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		return io.ReadAll(io.LimitReader(f, limit))
	}
	f, err := os.Open(target)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit))
}

func writeFileAtomicInRoot(root, target string, data []byte) error {
	if withinRoot(root, target) {
		return atomicWriteBeneath(root, target, data)
	}
	return atomicWrite(target, data)
}

// truncate memotong string di batas rune supaya UTF-8 tidak rusak.
// Idempoten: bila teks sudah berakhir dengan penanda potongan, penanda total
// aslinya dipertahankan (tidak dipotong ulang).
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	if n <= 0 {
		return ""
	}
	const marker = "\n... [dipotong, total "
	if i := strings.LastIndex(s, marker); i >= 0 && strings.HasSuffix(s, " byte]") && strings.Trim(s[i+len(marker):len(s)-len(" byte]")], "0123456789") == "" {
		return s
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + fmt.Sprintf("\n... [dipotong, total %d byte]", len(s))
}

// childEnv mengembalikan environment untuk sub-proses tanpa rahasia kontrol
// cfcode (token Web UI / nonce / key) yang tidak dibutuhkan tool generik.
func childEnv(extra ...string) []string {
	var out []string
	for _, kv := range os.Environ() {
		name := strings.SplitN(kv, "=", 2)[0]
		switch name {
		case "CFCODE_WEB_TOKEN", "CFCODE_ONCE_NONCE", "CFCODE_DESKTOP", "CFROUTER_API_KEY":
			continue
		}
		out = append(out, kv)
	}
	return append(out, extra...)
}

func execTool(name string, args map[string]any) string {
	return execToolCtx(context.Background(), name, args)
}

// execToolCtx meneruskan ctx (abort/Stop) ke tool yang menjalankan proses.
func execToolCtx(ctx context.Context, name string, args map[string]any) string {
	for _, t := range allTools() {
		if t.name == name && t.scriptPath != "" {
			return runPluginScript(ctx, t.scriptPath, argString(args, "input"))
		}
	}
	if strings.HasPrefix(name, "mcp_") {
		if out, ok := mcpCallByName(ctx, name, args); ok {
			return out
		}
	}
	switch name {
	case "read_file":
		return toolReadFile(args)
	case "list_dir":
		return toolListDir(args)
	case "grep":
		return toolGrep(args)
	case "fetch_url":
		return toolFetchURLCtx(ctx, args)
	case "write_file":
		return toolWriteFileCtx(ctx, args)
	case "edit_file":
		return toolEditFileCtx(ctx, args)
	case "run_command":
		return toolRunCommandCtx(ctx, args)
	case "subagent":
		return toolSubagent(ctx, args)
	}
	return "error: tool tidak dikenal: " + name
}

func toolReadFile(args map[string]any) string {
	p, err := resolvePath(argString(args, "path"))
	if err != nil {
		return "error: " + err.Error()
	}
	// Stat dulu (tanpa membuka): membuka FIFO bisa memblokir selamanya.
	linfo, err := os.Lstat(p)
	if err != nil {
		return "error: " + err.Error()
	}
	if linfo.Mode()&os.ModeSymlink == 0 && !linfo.Mode().IsRegular() {
		return "error: bukan file biasa"
	}
	info, err := os.Stat(p)
	if err != nil {
		return "error: " + err.Error()
	}
	if info.IsDir() {
		return "error: itu direktori, pakai list_dir"
	}
	if !info.Mode().IsRegular() {
		return "error: bukan file biasa"
	}
	if info.Size() > 5<<20 {
		return fmt.Sprintf("error: file terlalu besar (%d byte)", info.Size())
	}
	f, err := openReadInRoot(workspaceRoot(), p)
	if err != nil {
		return "error: " + err.Error()
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 5<<20))
	if err != nil {
		return "error: " + err.Error()
	}
	if !utf8.Valid(b) || bytes.IndexByte(b[:min(len(b), 4096)], 0) >= 0 {
		return "error: file biner, tidak bisa ditampilkan sebagai teks"
	}
	lines := strings.Split(string(b), "\n")
	offset := argInt(args, "offset", 1)
	if offset < 1 {
		offset = 1
	}
	limit := argInt(args, "limit", 400)
	if limit < 1 {
		limit = 400
	}
	start := offset - 1
	if start >= len(lines) {
		return fmt.Sprintf("error: offset %d di luar file (%d baris)", offset, len(lines))
	}
	end := start + limit
	if end > len(lines) {
		end = len(lines)
	}
	var sb strings.Builder
	for i := start; i < end; i++ {
		fmt.Fprintf(&sb, "%d|%s\n", i+1, lines[i])
	}
	if end < len(lines) {
		fmt.Fprintf(&sb, "... (%d baris lagi, pakai offset=%d)\n", len(lines)-end, end+1)
	}
	return truncate(sb.String(), maxToolOutput)
}

func toolListDir(args map[string]any) string {
	raw := argString(args, "path")
	if raw == "" {
		raw = "."
	}
	p, err := resolvePath(raw)
	if err != nil {
		return "error: " + err.Error()
	}
	wsRoot := workspaceRoot()
	var entries []os.DirEntry
	if withinRoot(wsRoot, p) {
		df, derr := openDirBeneath(wsRoot, p)
		if derr != nil {
			return "error: " + derr.Error()
		}
		entries, err = df.ReadDir(-1)
		_ = df.Close()
	} else {
		entries, err = os.ReadDir(p)
	}
	if err != nil {
		return "error: " + err.Error()
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	var sb strings.Builder
	for i, e := range entries {
		if i >= 500 {
			fmt.Fprintf(&sb, "... (%d entri lagi)\n", len(entries)-i)
			break
		}
		info, _ := e.Info()
		if e.IsDir() {
			fmt.Fprintf(&sb, "%s/\n", e.Name())
		} else if info != nil {
			fmt.Fprintf(&sb, "%s\t%d\n", e.Name(), info.Size())
		} else {
			fmt.Fprintf(&sb, "%s\n", e.Name())
		}
	}
	if sb.Len() == 0 {
		return "(direktori kosong)"
	}
	return truncate(sb.String(), maxToolOutput)
}

func toolGrep(args map[string]any) string {
	pattern := argString(args, "pattern")
	if pattern == "" {
		return "error: pattern kosong"
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return "error regex: " + err.Error()
	}
	raw := argString(args, "path")
	if raw == "" {
		raw = "."
	}
	root, err := resolvePath(raw)
	if err != nil {
		return "error: " + err.Error()
	}
	glob := argString(args, "glob")
	var sb strings.Builder
	matches := 0
	const maxMatches = 200
	var scanned int64
	const maxScanned = 64 << 20 // batas total byte yang dipindai
	skipDirs := map[string]bool{".git": true, "node_modules": true, "dist": true, "vendor": true, ".venv": true, "venv": true, "__pycache__": true, ".next": true, "build": true}
	info, err := os.Lstat(root)
	if err != nil {
		return "error: " + err.Error()
	}
	if !info.IsDir() {
		return grepFile(root, root, re, glob, &sb, &matches, maxMatches)
	}
	err = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p != root && skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		ti, err := d.Info()
		if err != nil || ti.Mode()&os.ModeSymlink != 0 || !ti.Mode().IsRegular() || ti.Size() > 2<<20 {
			return nil
		}
		if glob != "" {
			if ok, _ := filepath.Match(glob, ti.Name()); !ok {
				return nil
			}
		}
		if scanned > maxScanned {
			return io.EOF
		}
		rel, _ := filepath.Rel(root, p)
		scanOne(p, rel, re, &sb, &matches, maxMatches, &scanned)
		if matches >= maxMatches {
			return io.EOF
		}
		return nil
	})
	if err != nil && !errors.Is(err, io.EOF) {
		return "error: " + err.Error()
	}
	if matches == 0 {
		return "tidak ada hasil"
	}
	return truncate(sb.String(), maxToolOutput)
}

func grepFile(path, base string, re *regexp.Regexp, glob string, sb *strings.Builder, matches *int, maxMatches int) string {
	if glob != "" {
		if ok, _ := filepath.Match(glob, filepath.Base(path)); !ok {
			return "tidak ada hasil"
		}
	}
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() || info.Size() > 2<<20 {
		return "error: file bukan file biasa atau lebih dari 2 MB"
	}
	var scanned int64
	scanOne(path, filepath.Base(path), re, sb, matches, maxMatches, &scanned)
	if *matches == 0 {
		return "tidak ada hasil"
	}
	return truncate(sb.String(), maxToolOutput)
}

func scanOne(p, rel string, re *regexp.Regexp, sb *strings.Builder, matches *int, maxMatches int, scanned *int64) {
	b, err := readFileInRootLimit(workspaceRoot(), p, 4<<20)
	if err != nil || bytes.IndexByte(b[:min(len(b), 1024)], 0) >= 0 {
		return
	}
	*scanned += int64(len(b))
	for i, line := range strings.Split(string(b), "\n") {
		if re.MatchString(line) {
			fmt.Fprintf(sb, "%s:%d:%s\n", rel, i+1, truncate(line, 300))
			*matches++
			if *matches >= maxMatches {
				return
			}
		}
	}
}

// ---- fetch_url (butuh izin + blokir alamat lokal/privat) ------------------

func isPrivateIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified() || ip.IsMulticast() || ip.IsInterfaceLocalMulticast() {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		switch {
		case v4[0] == 0: // 0.0.0.0/8 → di Linux/BSD dirutekan ke loopback
			return true
		case v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127: // 100.64/10 CGNAT
			return true
		case v4[0] == 192 && v4[1] == 0 && v4[2] == 0: // 192.0.0.0/24
			return true
		case v4[0] == 198 && (v4[1] == 18 || v4[1] == 19): // 198.18/15 benchmark
			return true
		case v4[0] >= 240: // 240.0.0.0/4 reserved + broadcast
			return true
		}
		return false
	}
	// IPv6: hanya izinkan global unicast 2000::/3 yang bukan prefix khusus.
	// Prefix lain bisa menyematkan IPv4 (NAT64 64:ff9b::/96, 6to4 2002::/16,
	// IPv4-compatible ::/96, IPv4-mapped ::ffff:0:0/96, IPv4-translated
	// ::ffff:0:0:0/96, Teredo 2001::/32) sehingga berpotensi menembus
	// loopback/privat, atau memang reserved.
	v16 := ip.To16()
	if v16 == nil {
		return true
	}
	if v16[0]&0xe0 != 0x20 { // bukan 2000::/3
		return true
	}
	for _, pf := range specialIPv6Prefixes {
		if isIPv6Prefix(v16, pf.prefix, pf.bits) {
			return true
		}
	}
	return !ip.IsGlobalUnicast()
}

type ipv6Prefix struct {
	prefix []byte
	bits   int
}

// Prefix IPv6 khusus di dalam 2000::/3 yang tidak boleh diakses fetch_url.
var specialIPv6Prefixes = []ipv6Prefix{
	{[]byte{0x20, 0x01, 0x00}, 23},       // 2001::/23 IETF Protocol Assignments (termasuk Teredo 2001::/32)
	{[]byte{0x20, 0x01, 0x0d, 0xb8}, 32}, // 2001:db8::/32 dokumentasi
	{[]byte{0x20, 0x02}, 16},             // 2002::/16 6to4
	{[]byte{0x3f, 0xff, 0x00}, 20},       // 3fff::/20 dokumentasi
}

// isIPv6Prefix: apakah 16 byte IPv6 diawali prefix (panjang dalam bit).
func isIPv6Prefix(ip16, prefix []byte, bits int) bool {
	n := (bits + 7) / 8
	if len(ip16) < n || len(prefix) < n {
		return false
	}
	full := bits / 8
	for i := 0; i < full; i++ {
		if ip16[i] != prefix[i] {
			return false
		}
	}
	if bits%8 != 0 {
		mask := byte(0xff) << (8 - bits%8)
		if ip16[full]&mask != prefix[full]&mask {
			return false
		}
	}
	return true
}

var fetchClient = &http.Client{
	Timeout: 30 * time.Second,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 {
			return errors.New("terlalu banyak redirect")
		}
		return validatePublicURL(req.URL.String())
	},
	// Pin IP: tolak koneksi ke alamat privat pada level dial (menutup DNS
	// rebinding antara validasi dan koneksi).
	Transport: &http.Transport{
		Proxy: nil,
		DialContext: (&net.Dialer{
			Timeout: 10 * time.Second,
			Control: func(network, address string, c syscall.RawConn) error {
				host, _, err := net.SplitHostPort(address)
				if err != nil {
					return err
				}
				ip := net.ParseIP(host)
				if ip == nil || isPrivateIP(ip) {
					return fmt.Errorf("koneksi ke %s diblokir (alamat lokal/privat)", address)
				}
				return nil
			},
		}).DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
	},
}

func validatePublicURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("URL tidak valid: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("hanya http/https")
	}
	if u.User != nil {
		return errors.New("URL tidak boleh berisi userinfo (kredensial)")
	}
	host := u.Hostname()
	if host == "" {
		return errors.New("host kosong")
	}
	if ip := net.ParseIP(host); ip != nil {
		if isPrivateIP(ip) {
			return errors.New("alamat lokal/privat diblokir")
		}
		return nil
	}
	ips, err := net.LookupIP(host)
	if err != nil || len(ips) == 0 {
		return fmt.Errorf("DNS gagal untuk %s", host)
	}
	for _, ip := range ips {
		if isPrivateIP(ip) {
			return fmt.Errorf("host %s mengarah ke alamat lokal/privat", host)
		}
	}
	return nil
}

func toolFetchURLCtx(ctx context.Context, args map[string]any) string {
	u := argString(args, "url")
	if err := validatePublicURL(u); err != nil {
		return "error: " + err.Error()
	}
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return "error: " + err.Error()
	}
	req.Header.Set("User-Agent", "cfcode/"+Version)
	resp, err := fetchClient.Do(req)
	if err != nil {
		return "error: " + err.Error()
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 100<<10))
	if err != nil {
		return "error: " + err.Error()
	}
	if !utf8.Valid(b) {
		return fmt.Sprintf("error: konten biner (%d byte, HTTP %d)", len(b), resp.StatusCode)
	}
	prefix := ""
	if resp.StatusCode >= 400 {
		prefix = fmt.Sprintf("[HTTP %d]\n", resp.StatusCode)
	}
	return prefix + truncate(string(b), maxToolOutput)
}

// ---- write_file / edit_file (atomik) --------------------------------------

func atomicWrite(p string, data []byte) error {
	mode := os.FileMode(0o644)
	if st, err := os.Stat(p); err == nil {
		mode = st.Mode().Perm()
	}
	return atomicWriteMode(p, data, mode)
}

// atomicWriteMode menulis atomik dengan mode eksplisit untuk file baru
// (mode temp di-chmod SEBELUM rename supaya file tidak pernah hidup dengan
// izin longgar, walau sesaat).
func atomicWriteMode(p string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".cfcode-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, p); err != nil {
		return err
	}
	// fsync direktori supaya rename tidak hilang setelah crash.
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

type fileUndoSnapshot struct {
	path      string
	before    []byte
	existed   bool
	afterHash [32]byte
	expires   time.Time
}

var fileUndoMu sync.Mutex
var fileUndoSnapshots = map[string]fileUndoSnapshot{}

func registerFileUndo(path string, before []byte, existed bool, after []byte) string {
	id := randID()
	fileUndoMu.Lock()
	defer fileUndoMu.Unlock()
	now := time.Now()
	for k, v := range fileUndoSnapshots {
		if now.After(v.expires) {
			delete(fileUndoSnapshots, k)
		}
	}
	fileUndoSnapshots[id] = fileUndoSnapshot{path: path, before: append([]byte(nil), before...), existed: existed, afterHash: sha256.Sum256(after), expires: now.Add(30 * time.Minute)}
	// Batasi jumlah snapshot agar memori tidak tumbuh tanpa batas (maks 16).
	const maxUndoSnapshots = 16
	for len(fileUndoSnapshots) > maxUndoSnapshots {
		var oldestID string
		var oldest time.Time
		for k, v := range fileUndoSnapshots {
			if oldestID == "" || v.expires.Before(oldest) {
				oldestID, oldest = k, v.expires
			}
		}
		delete(fileUndoSnapshots, oldestID)
	}
	return id
}

// snapshotFileUndo mengambil salinan snapshot (tanpa menghapus) untuk checkpoint.
func snapshotFileUndo(id string) (fileUndoSnapshot, bool) {
	fileUndoMu.Lock()
	defer fileUndoMu.Unlock()
	v, ok := fileUndoSnapshots[id]
	return v, ok
}

// recordFileChange meneruskan snapshot perubahan file ke runAgent (checkpoint).
func recordFileChange(ctx context.Context, snap fileUndoSnapshot) {
	if rc, ok := runCtxFrom(ctx); ok && rc.recordFile != nil {
		rc.recordFile(snap)
	}
}

func takeFileUndo(id string) (fileUndoSnapshot, bool) {
	fileUndoMu.Lock()
	defer fileUndoMu.Unlock()
	v, ok := fileUndoSnapshots[id]
	delete(fileUndoSnapshots, id)
	return v, ok && time.Now().Before(v.expires)
}

func toolWriteFile(args map[string]any) string {
	return toolWriteFileCtx(context.Background(), args)
}

func toolWriteFileCtx(ctx context.Context, args map[string]any) string {
	p, err := resolvePath(argString(args, "path"))
	if err != nil {
		return "error: " + err.Error()
	}
	raw, ok := args["content"]
	if !ok {
		return "error: argumen content wajib ada (string)"
	}
	content, ok := raw.(string)
	if !ok {
		return "error: argumen content harus string"
	}
	root := workspaceRoot()
	if !withinRoot(root, p) && !fullAccessEnabled() {
		return "error: path di luar workspace"
	}
	var before []byte
	existed := false
	canUndo := true
	if info, serr := os.Stat(p); serr == nil {
		if !info.Mode().IsRegular() {
			return "error: bukan file biasa"
		}
		if info.Size() > 8<<20 {
			// Terlalu besar untuk snapshot undo: tulis tetap jalan, tanpa Undo.
			canUndo = false
		} else {
			before, err = readFileInRootLimit(root, p, 8<<20)
			if err != nil {
				return "error: " + err.Error()
			}
			existed = true
		}
	} else if !os.IsNotExist(serr) {
		return "error: " + serr.Error()
	}
	if err := writeFileAtomicInRoot(root, p, []byte(content)); err != nil {
		return "error: " + err.Error()
	}
	if canUndo {
		undoID := registerFileUndo(p, before, existed, []byte(content))
		args["_undo"] = map[string]any{"undo_id": undoID}
		if snap, ok := snapshotFileUndo(undoID); ok {
			recordFileChange(ctx, snap)
		}
	}
	return fmt.Sprintf("ok: menulis %s (%d byte)", p, len(content))
}

func toolEditFile(args map[string]any) string {
	return toolEditFileCtx(context.Background(), args)
}

func toolEditFileCtx(ctx context.Context, args map[string]any) string {
	p, err := resolvePath(argString(args, "path"))
	if err != nil {
		return "error: " + err.Error()
	}
	oldS := argString(args, "old_string")
	if oldS == "" {
		return "error: old_string kosong"
	}
	rawNew, ok := args["new_string"]
	if !ok {
		return "error: argumen new_string wajib ada (string)"
	}
	newS, ok := rawNew.(string)
	if !ok {
		return "error: argumen new_string harus string"
	}
	info, err := os.Stat(p)
	if err != nil {
		return "error: " + err.Error()
	}
	if !info.Mode().IsRegular() {
		return "error: bukan file biasa"
	}
	if info.Size() > 5<<20 {
		return fmt.Sprintf("error: file terlalu besar (%d byte) untuk edit_file", info.Size())
	}
	b, err := readFileInRootLimit(workspaceRoot(), p, 5<<20)
	if err != nil {
		return "error: " + err.Error()
	}
	text := string(b)
	count := strings.Count(text, oldS)
	if count == 0 {
		return "error: old_string tidak ditemukan di file"
	}
	if count > 1 && !argBool(args, "replace_all") {
		return fmt.Sprintf("error: old_string muncul %d kali; perpanjang konteks atau pakai replace_all", count)
	}
	newText := text
	if argBool(args, "replace_all") {
		newText = strings.ReplaceAll(text, oldS, newS)
	} else {
		newText = strings.Replace(text, oldS, newS, 1)
	}
	if err := writeFileAtomicInRoot(workspaceRoot(), p, []byte(newText)); err != nil {
		return "error: " + err.Error()
	}
	undoID := registerFileUndo(p, b, true, []byte(newText))
	args["_undo"] = map[string]any{"undo_id": undoID}
	if snap, ok := snapshotFileUndo(undoID); ok {
		recordFileChange(ctx, snap)
	}
	return fmt.Sprintf("ok: %d penggantian di %s", count, p)
}

// ---- run_command (process group + output terbatas) ------------------------

type limitedBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	max       int
	truncated bool
}

func (l *limitedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func (l *limitedBuffer) Truncated() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.truncated
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.buf.Len() < l.max {
		room := l.max - l.buf.Len()
		if room > len(p) {
			room = len(p)
		}
		l.buf.Write(p[:room])
		if room < len(p) {
			l.truncated = true
		}
	} else if len(p) > 0 {
		l.truncated = true
	}
	return len(p), nil
}

func toolRunCommandCtx(parent context.Context, args map[string]any) string {
	if parent == nil {
		parent = context.Background()
	}
	cmdStr := argString(args, "command")
	if cmdStr == "" {
		return "error: command kosong"
	}
	timeout := argInt(args, "timeout_s", 120)
	if timeout <= 0 {
		timeout = 120
	}
	if timeout > 600 {
		timeout = 600
	}
	ctx, cancel := context.WithTimeout(parent, time.Duration(timeout)*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "cmd", "/C", cmdStr)
	} else {
		cmd = exec.CommandContext(ctx, shellBinary(), "-c", cmdStr)
	}
	cmd.Dir = workspaceRoot()
	prepareCommand(cmd)
	cmd.Env = childEnv()
	out := &limitedBuffer{max: 1 << 20}
	cmd.Stdout = out
	cmd.Stderr = out
	cmd.Stdin = nil
	// Saat ctx selesai: bunuh seluruh process tree, dan jangan menunggu copy
	// pipe tanpa batas (anak yang melepas pipe bisa menggantung selamanya).
	cmd.Cancel = func() error {
		killProcessTree(cmd)
		return nil
	}
	cmd.WaitDelay = 3 * time.Second
	if err := cmd.Start(); err != nil {
		return "error: " + err.Error()
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		text := out.String()
		if out.Truncated() {
			text += "\n... [output dipotong 1 MB]"
		}
		code := 0
		if err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				code = ee.ExitCode()
			} else {
				text += "\nerror: " + err.Error()
			}
		}
		if strings.TrimSpace(text) == "" {
			text = "(tidak ada output)"
		}
		return fmt.Sprintf("exit=%d\n%s", code, truncate(text, maxToolOutput))
	case <-ctx.Done():
		killProcessTree(cmd)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			// proses masih menggantung walau sudah dibunuh: lepaskan, jangan blokir server.
			// (limitedBuffer ber-mutex, jadi pembacaan di bawah tetap aman.)
		}
		text := out.String()
		if parent.Err() != nil {
			return "error: dibatalkan\n" + truncate(text, 4000)
		}
		return fmt.Sprintf("error: timeout setelah %ds\n%s", timeout, truncate(text, 4000))
	}
}

// shellBinary memilih shell untuk tool: bash kalau ada, fallback sh (Android/Termux
// tidak selalu menyediakan bash di PATH).
func shellBinary() string {
	if p, err := exec.LookPath("bash"); err == nil {
		return p
	}
	if p, err := exec.LookPath("sh"); err == nil {
		return p
	}
	return "sh"
}

// runPluginScript menjalankan skrip plugin (bash/sh/python) dengan input di stdin.
func runPluginScript(parent context.Context, script, input string) string {
	root, err := filepath.EvalSymlinks(filepath.Dir(script))
	if err != nil {
		return "error: direktori plugin tidak valid: " + err.Error()
	}
	resolved, err := filepath.EvalSymlinks(script)
	if err != nil || !withinRoot(root, resolved) {
		return "error: skrip plugin keluar dari direktori plugin"
	}
	st, err := os.Stat(resolved)
	if err != nil || !st.Mode().IsRegular() {
		return "error: skrip plugin bukan file biasa"
	}
	script = resolved
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, 120*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	ext := strings.ToLower(filepath.Ext(script))
	if runtime.GOOS == "windows" {
		switch ext {
		case ".py":
			cmd = exec.CommandContext(ctx, "python", script)
		case ".js":
			cmd = exec.CommandContext(ctx, "node", script)
		case ".ps1":
			cmd = exec.CommandContext(ctx, "powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", script)
		default:
			cmd = exec.CommandContext(ctx, "cmd", "/C", script)
		}
	} else {
		switch ext {
		case ".py":
			cmd = exec.CommandContext(ctx, "python3", script)
		case ".js":
			cmd = exec.CommandContext(ctx, "node", script)
		default:
			cmd = exec.CommandContext(ctx, shellBinary(), script)
		}
	}
	cmd.Dir = workspaceRoot()
	cmd.Env = childEnv("CFCODE_PLUGIN=1")
	cmd.Stdin = strings.NewReader(input)
	out := &limitedBuffer{max: 1 << 20}
	cmd.Stdout = out
	cmd.Stderr = out
	prepareCommand(cmd)
	cmd.Cancel = func() error { killProcessTree(cmd); return nil }
	cmd.WaitDelay = 3 * time.Second
	if err := cmd.Run(); err != nil {
		return fmt.Sprintf("exit error: %v\n%s", err, truncate(out.String(), maxToolOutput))
	}
	text := out.String()
	if strings.TrimSpace(text) == "" {
		text = "(tidak ada output)"
	}
	return truncate(text, maxToolOutput)
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// describeArgs menyiapkan ringkasan argumen tool untuk kartu approval.
// Untuk tool mutating, argumen penting ditampilkan utuh (tidak dipotong such
// that ekor perintah/isi file bisa disembunyikan).
func describeArgs(name string, args map[string]any) string {
	switch name {
	case "run_command":
		return "command:\n" + argString(args, "command")
	case "write_file":
		content := argString(args, "content")
		return fmt.Sprintf("path: %s\ncontent: %d byte\n%s", argString(args, "path"), len(content), previewContent(content))
	case "edit_file":
		return fmt.Sprintf("path: %s\nold:\n%s\nnew:\n%s",
			argString(args, "path"), previewContent(argString(args, "old_string")), previewContent(argString(args, "new_string")))
	case "fetch_url":
		return "url: " + argString(args, "url")
	}
	b, err := json.Marshal(args)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// previewContent: tampilkan konten utuh sampai batas aman; di atas itu head+tail
// dengan penanda eksplisit supaya user tahu ada bagian yang tidak terlihat.
func previewContent(s string) string {
	const full = 16000 // tampilkan utuh sampai 16 KB
	const head = 8000
	const tail = 2000
	if len(s) <= full {
		return s
	}
	cutHead := head
	for cutHead > 0 && !utf8.RuneStart(s[cutHead]) {
		cutHead--
	}
	tailStart := len(s) - tail
	for tailStart < len(s) && !utf8.RuneStart(s[tailStart]) {
		tailStart++
	}
	return s[:cutHead] + fmt.Sprintf("\n\n>>> [%d byte di tengah TIDAK ditampilkan] <<<\n\n", len(s)-head-tail) + s[tailStart:]
}

func prettyArgs(args map[string]any) string {
	b, err := json.Marshal(args)
	if err != nil {
		return "{}"
	}
	return truncate(string(b), 800)
}
