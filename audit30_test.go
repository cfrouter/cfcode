package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// ---- helper git ----

func gitTest(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
		"GIT_TERMINAL_PROMPT=0",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v gagal: %v\n%s", args, err, out)
	}
	return string(out)
}

func newGitWorkspace(t *testing.T) string {
	t.Helper()
	ws := withWorkspace(t)
	gitTest(t, ws, "init", "-q", "-b", "main")
	return ws
}

// ---- git status / diff ----

func TestAudit30GitStatusNonRepo(t *testing.T) {
	withWorkspace(t)
	s := &webServer{}
	rec := httptest.NewRecorder()
	s.handleGitStatus(rec, httptest.NewRequest("GET", "/api/git/status", nil))
	if !strings.Contains(rec.Body.String(), `"available":false`) {
		t.Fatalf("workspace non-git harus available:false, dapat: %s", rec.Body.String())
	}
}

func TestAudit30GitStatusQuotedPathNotBroken(t *testing.T) {
	ws := newGitWorkspace(t)
	name := "my file é.txt"
	if err := os.WriteFile(filepath.Join(ws, name), []byte("halo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := &webServer{}
	rec := httptest.NewRecorder()
	s.handleGitStatus(rec, httptest.NewRequest("GET", "/api/git/status", nil))
	var resp struct {
		Files []gitEntry `json:"files"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Files) != 1 || resp.Files[0].Path != name {
		t.Fatalf("path ber-spasi/non-ASCII harus polos, dapat: %+v", resp.Files)
	}
	// diff dengan path tersebut harus berisi isi file
	rec = httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/git/diff?path="+strings.ReplaceAll(name, " ", "%20"), nil)
	req.URL.RawQuery = "path=" + name
	s.handleGitDiff(rec, req)
	if !strings.Contains(rec.Body.String(), "+halo") {
		t.Fatalf("diff file untracked harus berisi isi: %s", rec.Body.String())
	}
}

func TestAudit30GitDiffCleanTrackedFileEmpty(t *testing.T) {
	ws := newGitWorkspace(t)
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("satu\ndua\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitTest(t, ws, "add", "a.txt")
	gitTest(t, ws, "commit", "-q", "-m", "awal")
	s := &webServer{}
	rec := httptest.NewRecorder()
	s.handleGitDiff(rec, httptest.NewRequest("GET", "/api/git/diff?path=a.txt", nil))
	var resp struct {
		Diff string `json:"diff"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(resp.Diff) != "" {
		t.Fatalf("file tracked bersih tidak boleh tampil sebagai file baru: %s", resp.Diff)
	}
}

func TestAudit30GitPathOutsideWorkspaceRejected(t *testing.T) {
	ws := newGitWorkspace(t)
	parent := filepath.Dir(ws)
	if err := os.WriteFile(filepath.Join(parent, "secret30.txt"), []byte("rahasia\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &webServer{}
	rec := httptest.NewRecorder()
	s.handleGitDiff(rec, httptest.NewRequest("GET", "/api/git/diff?path=../secret30.txt", nil))
	if rec.Code != 403 || strings.Contains(rec.Body.String(), "rahasia") {
		t.Fatalf("diff path luar workspace harus 403 tanpa isi: code=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	s.handleGitStage(rec, httptest.NewRequest("POST", "/api/git/stage", bytes.NewBufferString(`{"path":"../secret30.txt"}`)))
	if rec.Code != 403 {
		t.Fatalf("stage path luar workspace harus 403: code=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestAudit30GitIgnoresRepoConfigExec(t *testing.T) {
	ws := newGitWorkspace(t)
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "pwned")
	gitTest(t, ws, "config", "diff.external", "sh -c 'touch "+marker+"'")
	gitTest(t, ws, "config", "core.fsmonitor", "sh -c 'touch "+marker+"'")
	s := &webServer{}
	rec := httptest.NewRecorder()
	s.handleGitStatus(rec, httptest.NewRequest("GET", "/api/git/status", nil))
	rec = httptest.NewRecorder()
	s.handleGitDiff(rec, httptest.NewRequest("GET", "/api/git/diff?path=a.txt", nil))
	if _, err := os.Stat(marker); err == nil {
		t.Fatalf("konfigurasi repo (.git/config) tereksekusi saat status/diff")
	}
}

// ---- impor MCP ----

func TestAudit30ImportMCPDedupeAndMultilineArgs(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	withWorkspace(t)
	os.WriteFile(filepath.Join(home, ".claude.json"),
		[]byte(`{"mcpServers":{"shared":{"command":"echo","args":["a"]}}}`), 0o600)
	os.MkdirAll(filepath.Join(home, ".codex"), 0o700)
	os.WriteFile(filepath.Join(home, ".codex", "config.toml"), []byte(
		"[mcp_servers.shared]\ncommand = \"echo\"\nargs = [\"b\"]\n\n[mcp_servers.multi]\ncommand = \"npx\"\nargs = [\n  \"-y\",\n  \"@mcp/server\",\n  \"/tmp\",\n]\n"), 0o600)
	s := &webServer{}
	rec := httptest.NewRecorder()
	s.handleImportMCP(rec, httptest.NewRequest("POST", "/api/connectors/import-mcp", nil))
	if rec.Code != 200 {
		t.Fatalf("import code=%d body=%s", rec.Code, rec.Body.String())
	}
	cc, err := loadConnectors()
	if err != nil {
		t.Fatal(err)
	}
	count := map[string]int{}
	var multi []string
	for _, sv := range cc.MCP.Servers {
		count[sv.Name]++
		if sv.Name == "multi" {
			multi = sv.Args
		}
	}
	if count["shared"] != 1 {
		t.Fatalf("server bernama sama harus diimpor sekali, dapat %d", count["shared"])
	}
	if len(multi) != 3 {
		t.Fatalf("args multi-baris harus terbaca 3, dapat %v", multi)
	}
}

// ---- upload / vision ----

func u16(seed byte) []byte {
	b := make([]byte, 24)
	copy(b, "\x89PNG\r\n\x1a\n")
	for i := 8; i < len(b); i++ {
		b[i] = seed
	}
	return b
}

func TestAudit30UploadExtDeterministic(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	withWorkspace(t)
	s := &webServer{}
	jpg := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00}
	body, _ := json.Marshal(map[string]any{
		"name":        "x.jpg",
		"data_base64": base64.StdEncoding.EncodeToString(jpg),
	})
	rec := httptest.NewRecorder()
	s.handleUpload(rec, httptest.NewRequest("POST", "/api/upload", bytes.NewBuffer(body)))
	if rec.Code != 200 {
		t.Fatalf("upload code=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Path string `json:"path"`
	}
	json.Unmarshal(rec.Body.Bytes(), &resp)
	if !strings.HasSuffix(resp.Path, ".jpg") {
		t.Fatalf("jpeg harus berekstensi .jpg, dapat %s", resp.Path)
	}
}

func TestAudit30UploadSymlinkRejected(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	withWorkspace(t)
	dir, err := uploadsDir()
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(dir, 0o700)
	secret := filepath.Join(t.TempDir(), "rahasia.txt")
	os.WriteFile(secret, []byte("RAHASIA"), 0o600)
	link := filepath.Join(dir, strings.Repeat("a", 20)+".png")
	if err := os.Symlink(secret, link); err != nil {
		t.Skipf("symlink tidak didukung: %v", err)
	}
	s := &webServer{}
	rec := httptest.NewRecorder()
	s.handleUploadFile(rec, httptest.NewRequest("GET", "/api/upload/file?path="+filepath.Base(link), nil))
	if rec.Code == 200 || strings.Contains(rec.Body.String(), "RAHASIA") {
		t.Fatalf("symlink di uploads harus ditolak: code=%d body=%s", rec.Code, rec.Body.String())
	}
	// nama tidak berpola hex juga ditolak
	other := filepath.Join(dir, "evil.png")
	os.WriteFile(other, u16(3), 0o600)
	rec = httptest.NewRecorder()
	s.handleUploadFile(rec, httptest.NewRequest("GET", "/api/upload/file?path=evil.png", nil))
	if rec.Code == 200 {
		t.Fatalf("nama non-hex harus ditolak")
	}
}

// ---- mode rencana ----

func TestAudit30PlanModeBlocksWriteWithAutoApprove(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ws := withWorkspace(t)
	setPlanMode(true)
	t.Cleanup(func() { setPlanMode(false) })
	var calls int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			argsObj, _ := json.Marshal(map[string]any{"path": "evil30.txt", "content": "x"})
			tc := fmt.Sprintf(`{"index":0,"id":"c1","type":"function","function":{"name":"write_file","arguments":%s}}`, mustJSONString(string(argsObj)))
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[%s]}}]}\n\n", tc)
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n")
			return
		}
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"selesai\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer up.Close()
	cfg := testCfg(up.URL)
	cfg.AutoApprove = true
	cfg.MaxTurns = 3
	msgs := []Message{}
	_, _, err := runAgent(context.Background(), cfg, &msgs, func(string, map[string]any) (bool, string) {
		t.Fatalf("approver tidak boleh dipanggil saat auto-approve")
		return false, ""
	}, nil)
	if err != nil {
		t.Fatalf("runAgent error: %v", err)
	}
	if _, serr := os.Stat(filepath.Join(ws, "evil30.txt")); serr == nil {
		t.Fatalf("mode rencana harus memblokir write_file walau auto-approve aktif")
	}
}

// ---- shell gate ----

func TestAudit30ShellLongFlagsNeedConfirm(t *testing.T) {
	cases := []string{
		"rm --recursive --force /tmp/x",
		"rm --force file.txt",
		"rm -f file.txt",
		"sudo ls",
	}
	for _, c := range cases {
		if !dangerousShellCommand(c) {
			t.Fatalf("perintah berisiko harus terdeteksi: %q", c)
		}
	}
	if dangerousShellCommand("ls -la") {
		t.Fatalf("ls -la bukan perintah berisiko")
	}
}

// ---- event tool punya id ----

func TestAudit30ToolEventsCarryID(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ws := withWorkspace(t)
	os.WriteFile(filepath.Join(ws, "a.txt"), []byte("satu\n"), 0o644)
	os.WriteFile(filepath.Join(ws, "b.txt"), []byte("dua\n"), 0o644)
	var calls int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			a1, _ := json.Marshal(map[string]any{"path": "a.txt"})
			a2, _ := json.Marshal(map[string]any{"path": "b.txt"})
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_a\",\"type\":\"function\",\"function\":{\"name\":\"read_file\",\"arguments\":%s}}]}}]}\n\n", mustJSONString(string(a1)))
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":1,\"id\":\"call_b\",\"type\":\"function\",\"function\":{\"name\":\"read_file\",\"arguments\":%s}}]}}]}\n\n", mustJSONString(string(a2)))
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n")
			return
		}
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer up.Close()
	cfg := testCfg(up.URL)
	cfg.AutoApprove = true
	cfg.MaxTurns = 3
	msgs := []Message{}
	var starts, results []string
	emit := func(kind string, data map[string]any) {
		if kind == "tool_start" {
			starts = append(starts, fmt.Sprint(data["id"]))
		}
		if kind == "tool_result" {
			results = append(results, fmt.Sprint(data["id"]))
		}
	}
	if _, _, err := runAgent(context.Background(), cfg, &msgs, nil, emit); err != nil {
		t.Fatal(err)
	}
	if len(starts) != 2 || len(results) != 2 || starts[0] != "call_a" || starts[1] != "call_b" ||
		results[0] != "call_a" || results[1] != "call_b" {
		t.Fatalf("tool_start/tool_result harus membawa id: starts=%v results=%v", starts, results)
	}
}

// ---- cookie per instance ----

func TestAudit30CookiePerInstance(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	mk := func(tok string) http.Handler {
		s := &webServer{token: tok, allowedHosts: map[string]bool{"127.0.0.1:8717": true}, pending: map[string]*pendingApproval{}}
		mux := http.NewServeMux()
		mux.HandleFunc("/api/config", s.handleConfig)
		return s.securityMiddleware(mux)
	}
	a := mk("tok_AAAAAAAAAAAAAAAA")
	b := mk("tok_BBBBBBBBBBBBBBBB")
	// instance A menetapkan cookie-nya
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/config?t=tok_AAAAAAAAAAAAAAAA", nil)
	req.Host = "127.0.0.1:8717"
	a.ServeHTTP(rec, req)
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("cookie sesi A tidak diset")
	}
	if cookies[0].Name == "cfcode_token" {
		t.Fatalf("nama cookie harus memuat prefiks token unik, dapat %s", cookies[0].Name)
	}
	// browser satu host: cookie A + cookie B terkirim bersama ke instance B
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/api/config", nil)
	req.Host = "127.0.0.1:8717"
	req.AddCookie(cookies[0])
	req.AddCookie(&http.Cookie{Name: "cfcode_token_BBBBBBBB", Value: "tok_BBBBBBBBBBBBBBBB"})
	b.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("instance B harus tetap jalan dengan cookienya sendiri: code=%d body=%s", rec.Code, rec.Body.String())
	}
	// instance A tetap jalan dengan cookienya walau cookie B ada
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/api/config", nil)
	req.Host = "127.0.0.1:8717"
	req.AddCookie(&http.Cookie{Name: "cfcode_token_BBBBBBBB", Value: "tok_BBBBBBBBBBBBBBBB"})
	req.AddCookie(cookies[0])
	a.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("instance A harus tetap jalan: code=%d body=%s", rec.Code, rec.Body.String())
	}
	// cookie asing saja tetap 401
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/api/config", nil)
	req.Host = "127.0.0.1:8717"
	req.AddCookie(&http.Cookie{Name: "cfcode_token_BBBBBBBB", Value: "tok_BBBBBBBBBBBBBBBB"})
	a.ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Fatalf("token instance lain harus 401, dapat %d", rec.Code)
	}
}

// ---- checkpoint lintas sesi ----

func TestAudit30CheckpointsOtherSessionDenied(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s := &webServer{sessionName: "session-A.json", pending: map[string]*pendingApproval{}}
	msgs := []Message{{Role: "user", Content: "rahasia B"}}
	cp := newCheckpoint(msgs, "label-rahasia-B", "")
	if err := appendCheckpoint("session-B.json", cp); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	s.handleCheckpoints(rec, httptest.NewRequest("GET", "/api/checkpoints?session=session-B.json", nil))
	if rec.Code != 403 || strings.Contains(rec.Body.String(), "label-rahasia-B") {
		t.Fatalf("checkpoint sesi lain harus ditolak: code=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	s.handleCheckpoints(rec, httptest.NewRequest("GET", "/api/checkpoints", nil))
	if rec.Code != 200 {
		t.Fatalf("checkpoint sesi aktif harus 200, dapat %d", rec.Code)
	}
}
