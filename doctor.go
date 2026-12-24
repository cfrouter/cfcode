package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// doctorCheck adalah satu hasil pemeriksaan kesehatan `cfcode doctor`.
type doctorCheck struct {
	Name   string
	Status string // ok | peringatan | gagal
	Detail string
}

// collectDoctorChecks memeriksa konfigurasi, workspace, sesi, automation,
// plugin, dan backend. Semua operasi hanya membaca (kecuali probe tulis
// workspace yang langsung dihapus).
func collectDoctorChecks(cfg Config) []doctorCheck {
	var checks []doctorCheck
	add := func(name, status, detail string) {
		checks = append(checks, doctorCheck{Name: name, Status: status, Detail: detail})
	}

	// Config file.
	if p, err := configPath(); err != nil {
		add("config", "gagal", err.Error())
	} else if b, rerr := os.ReadFile(p); rerr != nil {
		if os.IsNotExist(rerr) {
			add("config", "peringatan", "belum ada — jalankan `cfcode setup`")
		} else {
			add("config", "gagal", rerr.Error())
		}
	} else {
		var tmp Config
		if jerr := json.Unmarshal(b, &tmp); jerr != nil {
			add("config", "gagal", fmt.Sprintf("%s rusak: %v", p, jerr))
		} else if fi, serr := os.Stat(p); serr == nil && fi.Mode().Perm()&0o077 != 0 {
			add("config", "peringatan", fmt.Sprintf("izin file %o terlalu luas (harus 600)", fi.Mode().Perm()))
		} else {
			add("config", "ok", p)
		}
	}

	// Base URL, key, model.
	if err := validateBaseURL(cfg.BaseURL); err != nil {
		add("base_url", "gagal", err.Error())
	} else {
		add("base_url", "ok", cfg.BaseURL)
	}
	if cfg.APIKey == "" {
		add("api_key", "peringatan", "belum diatur (env CFROUTER_API_KEY atau `cfcode setup`)")
	} else {
		add("api_key", "ok", fmt.Sprintf("terisi (%d karakter)", len(cfg.APIKey)))
	}
	if strings.TrimSpace(cfg.Model) == "" {
		add("model", "gagal", "kosong")
	} else {
		add("model", "ok", cfg.Model)
	}

	// Workspace bisa ditulis.
	ws := workspaceRoot()
	if f, err := os.CreateTemp(ws, ".cfcode-doctor-*"); err != nil {
		add("workspace", "gagal", fmt.Sprintf("%s tidak bisa ditulis: %v", ws, err))
	} else {
		name := f.Name()
		_ = f.Close()
		_ = os.Remove(name)
		add("workspace", "ok", ws)
	}

	// Sesi.
	if dir, serr := sessionDir(); serr != nil {
		add("sesi", "peringatan", serr.Error())
	} else if entries, rerr := os.ReadDir(dir); rerr != nil {
		if os.IsNotExist(rerr) {
			add("sesi", "ok", "belum ada sesi")
		} else {
			add("sesi", "peringatan", rerr.Error())
		}
	} else {
		total, corrupt := 0, 0
		for _, e := range entries {
			if e.IsDir() || !strings.HasPrefix(e.Name(), "session-") || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			total++
			fi, ierr := e.Info()
			if ierr != nil || fi.Size() > 32<<20 {
				corrupt++
				continue
			}
			b, rerr := os.ReadFile(filepath.Join(dir, e.Name()))
			var msgs []Message
			if rerr != nil || json.Unmarshal(b, &msgs) != nil {
				corrupt++
			}
		}
		if corrupt > 0 {
			add("sesi", "peringatan", fmt.Sprintf("%d sesi, %d rusak (tidak terbaca)", total, corrupt))
		} else {
			add("sesi", "ok", fmt.Sprintf("%d sesi valid", total))
		}
	}

	// Automation.
	if _, lerr := loadAutomations(); lerr != nil {
		add("automations", "gagal", lerr.Error())
	} else {
		add("automations", "ok", "automations.json valid")
	}

	// Plugin.
	plist := currentPlugins()
	broken := 0
	for _, p := range plist {
		if p.Error != "" {
			broken++
		}
	}
	if broken > 0 {
		add("plugin", "peringatan", fmt.Sprintf("%d plugin, %d bermasalah", len(plist), broken))
	} else {
		add("plugin", "ok", fmt.Sprintf("%d plugin aktif/terpasang", len(plist)))
	}

	// Backend eksternal.
	var backendNames []string
	for _, b := range detectBackends() {
		if b.Available {
			v := b.Version
			if v == "" {
				v = "versi tidak diketahui"
			}
			backendNames = append(backendNames, b.Label+" ("+v+")")
		}
	}
	sort.Strings(backendNames)
	if len(backendNames) == 0 {
		add("backend", "ok", "tidak ada backend eksternal terpasang (opsional)")
	} else {
		add("backend", "ok", strings.Join(backendNames, ", "))
	}

	// Info mode akses & overlay env.
	_, _, _, _, fullEnv := envConfigOverlay()
	if cfg.FullAccess {
		add("akses", "peringatan", "mode Akses penuh aktif (tool boleh menyentuh file di luar workspace)")
	} else if fullEnv {
		add("akses", "peringatan", "CFCODE_FULL_ACCESS aktif lewat env")
	} else {
		add("akses", "ok", "workspace saja")
	}
	return checks
}

// doctorReport memformat hasil pemeriksaan dan melaporkan apakah semuanya
// bebas status gagal.
func doctorReport(checks []doctorCheck) (string, bool) {
	var sb strings.Builder
	ok := true
	for _, c := range checks {
		mark := "OK"
		switch c.Status {
		case "peringatan":
			mark = "PERINGATAN"
		case "gagal":
			mark = "GAGAL"
			ok = false
		}
		fmt.Fprintf(&sb, "%-11s %-14s %s\n", mark, c.Name, c.Detail)
	}
	return sb.String(), ok
}

// doctorJSONReport memformat hasil sebagai JSON untuk scripting/monitoring.
func doctorJSONReport(checks []doctorCheck) (string, bool) {
	ok := true
	items := make([]map[string]any, 0, len(checks))
	for _, c := range checks {
		if c.Status == "gagal" {
			ok = false
		}
		items = append(items, map[string]any{"name": c.Name, "status": c.Status, "detail": c.Detail})
	}
	b, _ := json.MarshalIndent(map[string]any{"ok": ok, "checks": items}, "", "  ")
	return string(b) + "\n", ok
}
