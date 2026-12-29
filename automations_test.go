package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseSchedule(t *testing.T) {
	if _, h, m, ok := parseSchedule("daily@09:30"); !ok || h != 9 || m != 30 {
		t.Fatalf("daily gagal: %v %d %d", ok, h, m)
	}
	days, h, m, ok := parseSchedule("weekdays@10:00")
	if !ok || h != 10 || m != 0 || days == nil || !days[time.Monday] || days[time.Sunday] {
		t.Fatalf("weekdays salah: %v %v %d %d", ok, days, h, m)
	}
	days, _, _, ok = parseSchedule("fri@16:00")
	if !ok || len(days) != 1 || !days[time.Friday] {
		t.Fatalf("fri salah: %v %v", ok, days)
	}
	for _, bad := range []string{"", "daily", "daily@25:00", "weekdays@9", "xyz@10:00", "fri@10:99"} {
		if _, _, _, ok := parseSchedule(bad); ok {
			t.Fatalf("%q seharusnya tidak valid", bad)
		}
	}
}

func TestScheduleDue(t *testing.T) {
	task := automationTask{ScheduleKey: "weekdays@09:00", Enabled: true}
	mon := time.Date(2026, 12, 21, 9, 0, 30, 0, time.Local) // Senin
	if mon.Weekday() != time.Monday {
		t.Skip("tanggal uji bukan Senin di zona waktu ini")
	}
	if !scheduleDue(task, mon) {
		t.Fatal("Senin 09:00 harus due")
	}
	if !scheduleDue(task, mon.Add(time.Minute)) {
		t.Fatal("09:01 harus tetap due bila ticker melewatkan menit jadwal")
	}
	sun := time.Date(2026, 12, 20, 9, 0, 0, 0, time.Local)
	if scheduleDue(task, sun) {
		t.Fatal("Minggu tidak boleh due untuk weekdays")
	}
	task.LastRun = mon.Format(time.RFC3339)
	if scheduleDue(task, mon) {
		t.Fatal("tidak boleh jalan dua kali di menit yang sama")
	}
}

func newAutoTestWeb(t *testing.T) *webServer {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	cfg := defaultConfig()
	cfg.APIKey = "sk-test"
	return &webServer{cfg: cfg, token: "tok_test_1234567890", allowedHosts: map[string]bool{"127.0.0.1:8717": true}, pending: map[string]*pendingApproval{}}
}

func TestAutomationCRUD(t *testing.T) {
	s := newAutoTestWeb(t)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/automations", s.handleAutomations)
	mux.HandleFunc("/api/automations/update", s.handleAutomationUpdate)
	mux.HandleFunc("/api/automations/delete", s.handleAutomationDelete)
	h := s.securityMiddleware(mux)

	w := reqWeb(h, "POST", "/api/automations", `{"name":"Daily brief","prompt":"ringkas","schedule_key":"weekdays@09:00","schedule_label":"Weekdays at 9:00"}`)
	if w.Code != 200 {
		t.Fatalf("create: code=%d body=%s", w.Code, w.Body.String())
	}
	var created struct {
		Task automationTask `json:"task"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil || created.Task.ID == "" {
		t.Fatalf("respons create tidak valid: %s", w.Body.String())
	}
	w = reqWeb(h, "GET", "/api/automations", "")
	if !strings.Contains(w.Body.String(), "Daily brief") {
		t.Fatalf("list tidak berisi task: %s", w.Body.String())
	}
	w = reqWeb(h, "POST", "/api/automations/update", `{"id":"`+created.Task.ID+`","enabled":false}`)
	if w.Code != 200 {
		t.Fatalf("update: code=%d body=%s", w.Code, w.Body.String())
	}
	list, _ := loadAutomations()
	if len(list) != 1 || list[0].Enabled {
		t.Fatalf("update tidak tersimpan: %+v", list)
	}
	// validasi input
	if w := reqWeb(h, "POST", "/api/automations", `{"name":"x","prompt":"y","schedule_key":"bogus"}`); w.Code != 400 {
		t.Fatalf("jadwal invalid harus 400, dapat %d", w.Code)
	}
	w = reqWeb(h, "POST", "/api/automations/delete", `{"id":"`+created.Task.ID+`"}`)
	if w.Code != 200 {
		t.Fatalf("delete: code=%d body=%s", w.Code, w.Body.String())
	}
	if got, _ := loadAutomations(); len(got) != 0 {
		t.Fatalf("task masih ada setelah delete: %+v", got)
	}
}

// File automations.json rusak tidak boleh dianggap "kosong" lalu ditimpa:
// handler harus mengembalikan error, menyimpan salinan .bak, dan tidak
// mengubah file aslinya.
func TestCorruptAutomationsNotOverwritten(t *testing.T) {
	s := newAutoTestWeb(t)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/automations", s.handleAutomations)
	mux.HandleFunc("/api/automations/update", s.handleAutomationUpdate)
	mux.HandleFunc("/api/automations/delete", s.handleAutomationDelete)
	h := s.securityMiddleware(mux)

	p, err := automationPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	broken := []byte(`{not json`)
	if err := os.WriteFile(p, broken, 0o600); err != nil {
		t.Fatal(err)
	}

	if w := reqWeb(h, "GET", "/api/automations", ""); w.Code != 500 {
		t.Fatalf("GET file rusak harus 500, dapat %d (%s)", w.Code, w.Body.String())
	}
	for _, tc := range []struct{ path, body string }{
		{"/api/automations", `{"name":"baru","prompt":"p","schedule_key":"daily@09:00"}`},
		{"/api/automations/update", `{"id":"auto-1","enabled":false}`},
		{"/api/automations/delete", `{"id":"auto-1"}`},
	} {
		if w := reqWeb(h, "POST", tc.path, tc.body); w.Code != 500 {
			t.Fatalf("POST %s saat file rusak harus 500, dapat %d (%s)", tc.path, w.Code, w.Body.String())
		}
	}
	got, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(broken) {
		t.Fatalf("file rusak berubah setelah request: %q", string(got))
	}
	if b, err := os.ReadFile(p + ".bak"); err != nil || string(b) != string(broken) {
		t.Fatalf("backup .bak tidak dibuat / isinya beda: %v %q", err, string(b))
	}
}

func TestPluginScaffoldCreatesFolder(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	name, dir, err := scaffoldPlugin("")
	if err != nil {
		t.Fatal(err)
	}
	if name != "my-plugin" {
		t.Fatalf("scaffold tanpa nama harus my-plugin, dapat %q", name)
	}
	b, err := os.ReadFile(filepath.Join(dir, "plugin.json"))
	if err != nil || !strings.Contains(string(b), `"name": "`+name+`"`) {
		t.Fatalf("plugin.json tidak valid: %v %s", err, string(b))
	}
	// scaffold kedua harus memakai nama berbeda
	name2, _, err := scaffoldPlugin("")
	if err != nil || name2 == name {
		t.Fatalf("scaffold kedua bentrok: %q vs %q (%v)", name, name2, err)
	}
}

func TestPluginScaffoldFullNameAndContents(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	name, dir, err := scaffoldPlugin("Linter Kuat!")
	if err != nil {
		t.Fatal(err)
	}
	if name != "linter-kuat" {
		t.Fatalf("nama user tidak tersanitasi: %q", name)
	}
	// folder bukan lagi kosong: manifest + skill + tool + README
	for _, f := range []string{"plugin.json", "gaya.md", "echo.py", "README.md"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Fatalf("file scaffold %s tidak dibuat: %v", f, err)
		}
	}
	manifest, _ := os.ReadFile(filepath.Join(dir, "plugin.json"))
	if !strings.Contains(string(manifest), `"skills"`) || !strings.Contains(string(manifest), `"tools"`) {
		t.Fatalf("manifest scaffold tidak lengkap: %s", manifest)
	}
	// nama khusus !! harus fallback my-plugin
	nameB, _, err := scaffoldPlugin("!!!")
	if err != nil || nameB == "!!!" {
		t.Fatalf("nama tidak valid harus fallback: %q (%v)", nameB, err)
	}
}

func TestPluginScaffoldHandlerHTTP(t *testing.T) {
	s, _ := newTestWeb(t)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/plugins/scaffold", s.handlePluginScaffold)
	h := s.securityMiddleware(mux)
	// GET ditolak
	if w := reqWeb(h, "GET", "/api/plugins/scaffold", ""); w.Code != 405 {
		t.Fatalf("GET harus 405, dapat %d", w.Code)
	}
	// body kosong → default my-plugin
	w := reqWeb(h, "POST", "/api/plugins/scaffold", "{}")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"name":"my-plugin"`) {
		t.Fatalf("POST {} code=%d body=%s", w.Code, w.Body.String())
	}
	// body dengan nama
	w = reqWeb(h, "POST", "/api/plugins/scaffold", `{"name":"Cek Kode"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"name":"cek-kode"`) {
		t.Fatalf("POST name code=%d body=%s", w.Code, w.Body.String())
	}
	// body invalid → 400
	if w := reqWeb(h, "POST", "/api/plugins/scaffold", "{bukan json"); w.Code != 400 {
		t.Fatalf("body invalid harus 400, dapat %d", w.Code)
	}
}
