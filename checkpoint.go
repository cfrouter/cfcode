package main

// Checkpoint sesi: sebelum tiap pesan user, riwayat percakapan + snapshot file
// yang akan diubah disimpan. User bisa memulihkan percakapan (dan file) ke
// kondisi sebelum turn tertentu lewat /undo atau /checkpoints (/restore).
//
// Disimpan per sesi di ~/.cfcode/checkpoints/<session>.checkpoints.json (0600),
// maks 20 checkpoint terakhir, maks 20 file per checkpoint, isi file <= 2 MB.

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

type checkpointFile struct {
	Path      string `json:"path"`
	Existed   bool   `json:"existed"`
	Before    string `json:"before,omitempty"` // base64 isi file sebelum perubahan
	AfterHash string `json:"after_hash,omitempty"`
	Bytes     int    `json:"bytes,omitempty"`
	Omitted   string `json:"omitted,omitempty"`
}

type checkpoint struct {
	ID    string           `json:"id"`
	At    string           `json:"at"`
	Label string           `json:"label"`
	Msgs  []Message        `json:"msgs"`
	Files []checkpointFile `json:"files,omitempty"`
}

const (
	maxCheckpoints       = 20
	maxCheckpointFiles   = 20
	maxCheckpointBytes   = 2 << 20
	checkpointFileSuffix = ".checkpoints.json"
)

func checkpointsDir() (string, error) {
	d, err := userConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "checkpoints"), nil
}

func checkpointPath(sessionName string) (string, error) {
	dir, err := checkpointsDir()
	if err != nil {
		return "", err
	}
	base := strings.TrimSuffix(filepath.Base(sessionName), ".json")
	return filepath.Join(dir, base+checkpointFileSuffix), nil
}

func loadCheckpoints(sessionName string) []checkpoint {
	if strings.TrimSpace(sessionName) == "" {
		return nil
	}
	p, err := checkpointPath(sessionName)
	if err != nil {
		return nil
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	var list []checkpoint
	if err := json.Unmarshal(b, &list); err != nil {
		return nil
	}
	return list
}

func saveCheckpoints(sessionName string, list []checkpoint) error {
	if strings.TrimSpace(sessionName) == "" {
		return nil
	}
	if len(list) > maxCheckpoints {
		list = list[len(list)-maxCheckpoints:]
	}
	dir, err := checkpointsDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	p, err := checkpointPath(sessionName)
	if err != nil {
		return err
	}
	b, err := json.Marshal(list)
	if err != nil {
		return err
	}
	if err := atomicWriteMode(p, b, 0o600); err != nil {
		return err
	}
	return nil
}

// appendCheckpoint menambah checkpoint ke daftar sesi (dipotong maks 20).
func appendCheckpoint(sessionName string, cp checkpoint) error {
	list := append(loadCheckpoints(sessionName), cp)
	return saveCheckpoints(sessionName, list)
}

// checkpointFilesFromSnaps mengubah snapshot file undo menjadi entri checkpoint.
// File yang terlalu besar / bukan file biasa ditandai Omitted.
func checkpointFilesFromSnaps(snaps []fileUndoSnapshot) []checkpointFile {
	out := []checkpointFile{}
	seen := map[string]bool{}
	for _, s := range snaps {
		if len(out) >= maxCheckpointFiles {
			break
		}
		rel := s.path
		if r, err := filepath.Rel(workspaceRoot(), s.path); err == nil && !strings.HasPrefix(r, "..") {
			rel = r
		}
		// Satu file bisa ditulis beberapa kali dalam satu turn: snapshot
		// PERTAMA adalah isi sebelum turn — pakai itu saja (entri berikutnya
		// berisi isi antara, kalau diterapkan berurutan akan merusak restore).
		if seen[s.path] {
			continue
		}
		seen[s.path] = true
		if len(s.before) > maxCheckpointBytes {
			out = append(out, checkpointFile{Path: rel, Existed: s.existed, Omitted: "terlalu besar"})
			continue
		}
		out = append(out, checkpointFile{
			Path:    rel,
			Existed: s.existed,
			Before:  base64.StdEncoding.EncodeToString(s.before),
			Bytes:   len(s.before),
		})
	}
	return out
}

func newCheckpoint(msgs []Message, label, textAfter string) checkpoint {
	if len(label) > 80 {
		cut := 80
		for cut > 0 && !utf8.RuneStart(label[cut]) {
			cut--
		}
		label = label[:cut] + "…"
	}
	cp := checkpoint{
		ID:    "cp-" + randHex(4),
		At:    time.Now().Format(time.RFC3339),
		Label: label,
	}
	if len(msgs) > 0 {
		cp.Msgs = make([]Message, len(msgs))
		copy(cp.Msgs, msgs)
	}
	return cp
}

// ---- handler HTTP checkpoint / ultracode ----

func (s *webServer) handleCheckpoints(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan GET"})
		return
	}
	name := strings.TrimSpace(r.URL.Query().Get("session"))
	s.mu.Lock()
	cur := s.sessionName
	s.mu.Unlock()
	if name != "" && name != cur {
		// Jangan bocorkan checkpoint (label & daftar file) sesi lain.
		writeJSON(w, 403, map[string]any{"error": "hanya sesi aktif yang bisa dilihat checkpoinnya"})
		return
	}
	if name == "" {
		name = cur
	}
	list := loadCheckpoints(name)
	type cpView struct {
		ID    string   `json:"id"`
		At    string   `json:"at"`
		Label string   `json:"label"`
		Files []string `json:"files"`
	}
	out := []cpView{}
	for _, c := range list {
		v := cpView{ID: c.ID, At: c.At, Label: c.Label, Files: []string{}}
		for _, f := range c.Files {
			v.Files = append(v.Files, f.Path)
		}
		out = append(out, v)
	}
	writeJSON(w, 200, map[string]any{"session": name, "checkpoints": out})
}

// handleCheckpointRestore memulihkan percakapan ke kondisi sebelum turn
// tertentu (default checkpoint terakhir). restore_files=true ikut memulihkan isi
// file dari snapshot sebelum perubahan.
func (s *webServer) handleCheckpointRestore(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan POST"})
		return
	}
	var body struct {
		ID           string `json:"id"`
		RestoreFiles bool   `json:"restore_files"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil {
		writeJSON(w, 400, map[string]any{"error": "body JSON tidak valid"})
		return
	}
	s.mu.Lock()
	if s.busy {
		s.mu.Unlock()
		writeJSON(w, 409, map[string]any{"error": "masih ada permintaan yang berjalan; tunggu selesai"})
		return
	}
	sessionName := s.sessionName
	s.mu.Unlock()
	if sessionName == "" {
		writeJSON(w, 400, map[string]any{"error": "belum ada sesi aktif"})
		return
	}
	cp, restoredFiles, failedFiles, remaining, rerr := applyCheckpointRestore(sessionName, body.ID, body.RestoreFiles)
	if rerr != nil {
		writeJSON(w, 404, map[string]any{"error": rerr.Error()})
		return
	}
	s.mu.Lock()
	s.msgs = append([]Message(nil), cp.Msgs...)
	s.approveAlways = false
	s.mu.Unlock()
	writeJSON(w, 200, map[string]any{
		"ok":            true,
		"restored":      cp.ID,
		"label":         cp.Label,
		"messages":      len(cp.Msgs),
		"files":         restoredFiles,
		"files_failed":  failedFiles,
		"remaining":     remaining,
		"restore_files": body.RestoreFiles,
	})
}

func (s *webServer) handleUltracode(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case "GET":
		writeJSON(w, 200, map[string]any{"enabled": ultracodeEnabled()})
	case "POST":
		var body struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil {
			writeJSON(w, 400, map[string]any{"error": "body JSON tidak valid"})
			return
		}
		setUltracodeMode(body.Enabled)
		writeJSON(w, 200, map[string]any{"ok": true, "enabled": ultracodeEnabled()})
	default:
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan GET/POST"})
	}
}

// saveTurnCheckpoint menyimpan checkpoint dari turn yang baru selesai.
func saveTurnCheckpoint(sessionPath string, preMsgs []Message, label string, snaps []fileUndoSnapshot) {
	if strings.TrimSpace(sessionPath) == "" {
		return
	}
	cp := newCheckpoint(preMsgs, label, "")
	cp.Files = checkpointFilesFromSnaps(snaps)
	_ = appendCheckpoint(filepath.Base(sessionPath), cp)
}

// applyCheckpointRestore memulihkan sesi ke checkpoint id (kosong = terbaru).
// restoreFiles=true ikut memulihkan isi file. Mengembalikan checkpoint yang
// dipakai, daftar file yang dipulihkan/gagal, dan sisa checkpoint.
func applyCheckpointRestore(sessionName, id string, restoreFiles bool) (cp checkpoint, files, failed []string, remaining int, err error) {
	if strings.TrimSpace(sessionName) == "" {
		return cp, nil, nil, 0, errors.New("belum ada sesi aktif")
	}
	list := loadCheckpoints(sessionName)
	if len(list) == 0 {
		return cp, nil, nil, 0, errors.New("belum ada checkpoint untuk sesi ini")
	}
	idx := len(list) - 1
	if strings.TrimSpace(id) != "" {
		idx = -1
		for i, c := range list {
			if c.ID == id {
				idx = i
				break
			}
		}
		if idx < 0 {
			return cp, nil, nil, 0, errors.New("checkpoint tidak ditemukan")
		}
	}
	cp = list[idx]
	files = []string{}
	failed = []string{}
	if restoreFiles {
		for _, f := range cp.Files {
			if f.Omitted != "" {
				failed = append(failed, f.Path+" ("+f.Omitted+")")
				continue
			}
			data, derr := base64.StdEncoding.DecodeString(f.Before)
			if derr != nil {
				failed = append(failed, f.Path+" (data rusak)")
				continue
			}
			target, terr := resolvePath(f.Path)
			if terr != nil {
				failed = append(failed, f.Path+" ("+terr.Error()+")")
				continue
			}
			if !f.Existed {
				if rerr := os.Remove(target); rerr != nil && !os.IsNotExist(rerr) {
					failed = append(failed, f.Path+" ("+rerr.Error()+")")
					continue
				}
				files = append(files, f.Path+" (dihapus)")
				continue
			}
			if werr := writeFileAtomicInRoot(workspaceRoot(), target, data); werr != nil {
				failed = append(failed, f.Path+" ("+werr.Error()+")")
				continue
			}
			files = append(files, f.Path)
		}
	}
	_, _ = saveSession(sessionName, cp.Msgs)
	rest := append([]checkpoint{}, list[:idx]...)
	_ = saveCheckpoints(sessionName, rest)
	return cp, files, failed, len(rest), nil
}
