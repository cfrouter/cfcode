package main

// Automation tasks: tugas terjadwal yang menjalankan prompt agent secara
// otomatis di workspace. Disimpan di ~/.cfcode/automations.json dan
// dijalankan scheduler saat `cfcode web` hidup.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type automationTask struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Prompt         string `json:"prompt"`
	ScheduleKey    string `json:"schedule_key"`   // mis. "weekdays@09:00", "daily@10:00", "fri@16:00"
	ScheduleLabel  string `json:"schedule_label"` // mis. "Weekdays at 9:00"
	Enabled        bool   `json:"enabled"`
	AllowMutations bool   `json:"allow_mutations"`
	Ended          bool   `json:"ended"`
	CreatedAt      string `json:"created_at"`
	LastRun        string `json:"last_run,omitempty"`
	LastStatus     string `json:"last_status,omitempty"`
}

var automationMu sync.Mutex

func automationPath() (string, error) {
	d, err := userConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "automations.json"), nil
}

// loadAutomations membaca daftar task dari disk. File yang rusak TIDAK
// dianggap kosong: isinya disalin ke .bak lalu error dikembalikan supaya
// pemanggil tidak menimpa data user dengan daftar kosong.
func loadAutomations() ([]automationTask, error) {
	p, err := automationPath()
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var list []automationTask
	if err := json.Unmarshal(b, &list); err != nil {
		backup := p + ".bak"
		_ = os.WriteFile(backup, b, 0o600)
		return nil, fmt.Errorf("automations.json rusak (%v); salinan disimpan di %s", err, backup)
	}
	return list, nil
}

func saveAutomations(list []automationTask) error {
	p, err := automationPath()
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	if err := atomicWrite(p, append(b, '\n')); err != nil {
		return err
	}
	return os.Chmod(p, 0o600)
}

// parseSchedule membaca "<days>@HH:MM". days: daily | weekdays | mon..sun (boleh
// dipisah koma). Mengembalikan set hari (kosong = semua hari) plus jam/menit.
func parseSchedule(key string) (days map[time.Weekday]bool, hour, minute int, ok bool) {
	parts := strings.SplitN(strings.TrimSpace(key), "@", 2)
	if len(parts) != 2 {
		return nil, 0, 0, false
	}
	hm := strings.SplitN(parts[1], ":", 2)
	if len(hm) != 2 {
		return nil, 0, 0, false
	}
	h, err1 := strconv.Atoi(hm[0])
	m, err2 := strconv.Atoi(hm[1])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return nil, 0, 0, false
	}
	switch strings.ToLower(parts[0]) {
	case "daily", "", "*":
		return nil, h, m, true
	case "weekdays":
		return map[time.Weekday]bool{time.Monday: true, time.Tuesday: true, time.Wednesday: true, time.Thursday: true, time.Friday: true}, h, m, true
	}
	names := map[string]time.Weekday{
		"sun": time.Sunday, "mon": time.Monday, "tue": time.Tuesday, "wed": time.Wednesday,
		"thu": time.Thursday, "fri": time.Friday, "sat": time.Saturday,
	}
	set := map[time.Weekday]bool{}
	for _, n := range strings.Split(strings.ToLower(parts[0]), ",") {
		wd, found := names[strings.TrimSpace(n)]
		if !found {
			return nil, 0, 0, false
		}
		set[wd] = true
	}
	if len(set) == 0 {
		return nil, 0, 0, false
	}
	return set, h, m, true
}

// claimAutomationLock mengklaim slot (task, menit) dengan file O_EXCL supaya
// dua proses `cfcode web` yang hidup bersamaan tidak menjalankan task yang sama.
func claimAutomationLock(id string, now time.Time) bool {
	d, err := userConfigDir()
	if err != nil {
		return false
	}
	lockDir := filepath.Join(d, "automations.locks")
	if err := os.MkdirAll(lockDir, 0o700); err != nil {
		return false
	}
	safeID := sanitizeToolName(id)
	if safeID == "" || safeID == "unnamed" {
		safeID = "task"
	}
	name := safeID + "-" + now.Format("20060102-1504") + ".lock"
	f, err := os.OpenFile(filepath.Join(lockDir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return false
	}
	_, _ = f.WriteString(now.Format(time.RFC3339))
	_ = f.Close()
	// bersihkan lock lama (lebih dari 2 hari) — jarang, tidak mahal.
	if entries, err := os.ReadDir(lockDir); err == nil && len(entries) > 200 {
		for _, e := range entries {
			if fi, err := e.Info(); err == nil && now.Sub(fi.ModTime()) > 48*time.Hour {
				_ = os.Remove(filepath.Join(lockDir, e.Name()))
			}
		}
	}
	return true
}

// scheduleDue melaporkan apakah task harus jalan pada menit `now`.
func scheduleDue(t automationTask, now time.Time) bool {
	days, h, m, ok := parseSchedule(t.ScheduleKey)
	if !ok {
		return false
	}
	if now.Hour() < h || (now.Hour() == h && now.Minute() < m) {
		return false
	}
	if days != nil && !days[now.Weekday()] {
		return false
	}
	// Jalankan sekali pada slot jadwal hari ini, termasuk bila ticker baru
	// hidup setelah menit jadwal lewat. LastRun mencegah pengulangan.
	scheduled := time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, now.Location())
	if t.LastRun != "" {
		if lt, err := time.Parse(time.RFC3339, t.LastRun); err == nil {
			if !lt.Before(scheduled) {
				return false
			}
		}
	}
	return true
}

// startAutomationScheduler menjalankan loop pengecekan tugas terjadwal.
// Dipanggil sekali saat server web start.
func (s *webServer) startAutomationScheduler() {
	go func() {
		runDue := func() {
			automationMu.Lock()
			list, lerr := loadAutomations()
			if lerr != nil {
				automationMu.Unlock()
				fmt.Fprintln(os.Stderr, "peringatan automation:", lerr)
				return
			}
			now := time.Now()
			var due []automationTask
			changed := false
			for i := range list {
				if !list[i].Enabled || list[i].Ended {
					continue
				}
				if scheduleDue(list[i], now) {
					// Kunci per task+menit: kalau dua instance `cfcode web`
					// hidup bersamaan hanya satu yang boleh menjalankan.
					if !claimAutomationLock(list[i].ID, now) {
						continue
					}
					list[i].LastRun = now.Format(time.RFC3339)
					list[i].LastStatus = "running"
					due = append(due, list[i])
					changed = true
				}
			}
			if changed {
				if serr := saveAutomations(list); serr != nil {
					fmt.Fprintln(os.Stderr, "peringatan automation: gagal simpan status:", serr)
				}
			}
			automationMu.Unlock()
			for _, t := range due {
				task := t
				go s.runAutomationTask(task)
			}
		}
		runDue()
		t := time.NewTicker(20 * time.Second)
		defer t.Stop()
		for range t.C {
			runDue()
		}
	}()
}

// runAutomationTask menjalankan prompt tugas lewat agent loop, menyimpan
// sesinya, lalu memperbarui status terakhir.
func (s *webServer) runAutomationTask(task automationTask) {
	s.mu.Lock()
	cfg := s.cfg
	s.mu.Unlock()
	// Tugas otomatis TIDAK boleh mewarisi auto-approve global: kebijakan izin
	// hanya dari task.AllowMutations (lewat closure approve di bawah).
	cfg.AutoApprove = false
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	msgs := []Message{{Role: "user", Content: task.Prompt}}
	approve := func(name string, args map[string]any) (bool, string) {
		if task.AllowMutations {
			return true, "kebijakan tugas otomatis: perubahan file/perintah diizinkan"
		}
		return false, "automation task: tool butuh persetujuan manual (aktifkan allow_mutations untuk task ini)"
	}
	_, _, err := runAgent(ctx, cfg, &msgs, approve, nil)
	if _, serr := saveSession("", msgs); serr != nil {
		if err != nil {
			err = errors.Join(err, fmt.Errorf("gagal simpan sesi: %v", serr))
		} else {
			err = fmt.Errorf("gagal simpan sesi: %v", serr)
		}
	}
	automationMu.Lock()
	list, lerr := loadAutomations()
	if lerr != nil {
		automationMu.Unlock()
		fmt.Fprintln(os.Stderr, "peringatan automation:", lerr)
		return
	}
	for i := range list {
		if list[i].ID == task.ID {
			list[i].LastRun = time.Now().Format(time.RFC3339)
			if err != nil {
				list[i].LastStatus = "error: " + err.Error()
			} else {
				list[i].LastStatus = "ok"
			}
		}
	}
	if serr := saveAutomations(list); serr != nil {
		fmt.Fprintln(os.Stderr, "peringatan automation: gagal simpan hasil:", serr)
	}
	automationMu.Unlock()
}

func (s *webServer) handleAutomations(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case "GET":
		automationMu.Lock()
		list, lerr := loadAutomations()
		automationMu.Unlock()
		if lerr != nil {
			writeJSON(w, 500, map[string]any{"error": lerr.Error()})
			return
		}
		if list == nil {
			list = []automationTask{}
		}
		writeJSON(w, 200, map[string]any{"tasks": list})
	case "POST":
		var body struct {
			Name           string `json:"name"`
			Prompt         string `json:"prompt"`
			ScheduleKey    string `json:"schedule_key"`
			ScheduleLabel  string `json:"schedule_label"`
			AllowMutations bool   `json:"allow_mutations"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
			writeJSON(w, 400, map[string]any{"error": "body JSON tidak valid"})
			return
		}
		body.Name = strings.TrimSpace(body.Name)
		body.Prompt = strings.TrimSpace(body.Prompt)
		if body.Name == "" || body.Prompt == "" {
			writeJSON(w, 400, map[string]any{"error": "nama dan prompt wajib diisi"})
			return
		}
		if _, _, _, ok := parseSchedule(body.ScheduleKey); !ok {
			writeJSON(w, 400, map[string]any{"error": "jadwal tidak valid (contoh: daily@09:00, weekdays@10:00, fri@16:00)"})
			return
		}
		if body.ScheduleLabel == "" {
			body.ScheduleLabel = body.ScheduleKey
		}
		task := automationTask{
			ID:             "auto-" + randHex(4),
			Name:           body.Name,
			Prompt:         body.Prompt,
			ScheduleKey:    body.ScheduleKey,
			ScheduleLabel:  body.ScheduleLabel,
			Enabled:        true,
			AllowMutations: body.AllowMutations,
			CreatedAt:      time.Now().Format(time.RFC3339),
		}
		automationMu.Lock()
		list, lerr := loadAutomations()
		if lerr != nil {
			automationMu.Unlock()
			writeJSON(w, 500, map[string]any{"error": lerr.Error()})
			return
		}
		list = append(list, task)
		err := saveAutomations(list)
		automationMu.Unlock()
		if err != nil {
			writeJSON(w, 500, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "task": task})
	default:
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan GET/POST"})
	}
}

func (s *webServer) handleAutomationUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan POST"})
		return
	}
	var body struct {
		ID             string `json:"id"`
		Enabled        *bool  `json:"enabled"`
		AllowMutations *bool  `json:"allow_mutations"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, 400, map[string]any{"error": "body JSON tidak valid"})
		return
	}
	automationMu.Lock()
	defer automationMu.Unlock()
	list, lerr := loadAutomations()
	if lerr != nil {
		writeJSON(w, 500, map[string]any{"error": lerr.Error()})
		return
	}
	found := false
	for i := range list {
		if list[i].ID == body.ID {
			if body.Enabled != nil {
				list[i].Enabled = *body.Enabled
			}
			if body.AllowMutations != nil {
				list[i].AllowMutations = *body.AllowMutations
			}
			found = true
		}
	}
	if !found {
		writeJSON(w, 404, map[string]any{"error": "tugas otomatis tidak ditemukan"})
		return
	}
	if err := saveAutomations(list); err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *webServer) handleAutomationDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan POST"})
		return
	}
	var body struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, 400, map[string]any{"error": "body JSON tidak valid"})
		return
	}
	automationMu.Lock()
	defer automationMu.Unlock()
	list, lerr := loadAutomations()
	if lerr != nil {
		writeJSON(w, 500, map[string]any{"error": lerr.Error()})
		return
	}
	out := list[:0]
	found := false
	for _, t := range list {
		if t.ID == body.ID {
			found = true
			continue
		}
		out = append(out, t)
	}
	if !found {
		writeJSON(w, 404, map[string]any{"error": "tugas otomatis tidak ditemukan"})
		return
	}
	if err := saveAutomations(out); err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
