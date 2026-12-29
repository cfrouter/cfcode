package main

// Lampiran gambar (vision): user menempel/memilih gambar -> disimpan sebagai
// file di ~/.cfcode/uploads (bukan base64 di dalam sesi), lalu pesan user
// dikirim ke upstream sebagai array multi-part {type:text} + {type:image_url}.
//
// Kompatibel: gateway yang hanya menerima content string tetap bisa dipakai —
// saat request dengan gambar ditolak 400, chatStream mengulang sekali tanpa
// bagian gambar dan memberi tahu user lewat event warn.

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// Upload = satu gambar yang dilampirkan ke pesan.
type Upload struct {
	Path string `json:"path"` // relatif terhadap ~/.cfcode/uploads
	Name string `json:"name"`
	Mime string `json:"mime"`
	Size int    `json:"size"`
}

// uploadsDir = ~/.cfcode/uploads (0600 per file, 0700 dir).
func uploadsDir() (string, error) {
	d, err := userConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "uploads"), nil
}

var allowedImageExt = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".webp": "image/webp",
	".gif":  "image/gif",
}

// imageExtForMime memilih ekstensi tetap per mime (jpeg → .jpg) supaya nama
// file deterministik dan tidak bikin duplikat untuk isi yang sama.
func imageExtForMime(mime string) string {
	switch mime {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	}
	return ".png"
}

// sniffImageMime menentukan mime dari magic bytes; "" = bukan gambar dikenal.
func sniffImageMime(b []byte) string {
	switch {
	case len(b) >= 8 && string(b[:8]) == "\x89PNG\r\n\x1a\n":
		return "image/png"
	case len(b) >= 3 && b[0] == 0xFF && b[1] == 0xD8 && b[2] == 0xFF:
		return "image/jpeg"
	case len(b) >= 6 && (string(b[:6]) == "GIF87a" || string(b[:6]) == "GIF89a"):
		return "image/gif"
	case len(b) >= 12 && string(b[0:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return "image/webp"
	}
	return ""
}

const maxUploadBytes = 6 << 20

// handleUpload: POST {name, data_base64} → simpan ke ~/.cfcode/uploads.
func (s *webServer) handleUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan POST"})
		return
	}
	var body struct {
		Name string `json:"name"`
		Data string `json:"data_base64"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 12<<20)).Decode(&body); err != nil {
		writeJSON(w, 400, map[string]any{"error": "body JSON tidak valid"})
		return
	}
	data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(body.Data))
	if err != nil {
		writeJSON(w, 400, map[string]any{"error": "data_base64 tidak valid"})
		return
	}
	if len(data) == 0 {
		writeJSON(w, 400, map[string]any{"error": "gambar kosong"})
		return
	}
	if len(data) > maxUploadBytes {
		writeJSON(w, 413, map[string]any{"error": fmt.Sprintf("gambar terlalu besar (maks %d MB)", maxUploadBytes>>20)})
		return
	}
	mime := sniffImageMime(data)
	if mime == "" {
		writeJSON(w, 400, map[string]any{"error": "format gambar tidak didukung (png/jpg/webp/gif)"})
		return
	}
	dir, err := uploadsDir()
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	ext := imageExtForMime(mime)
	sum := sha256.Sum256(data)
	fileName := hex.EncodeToString(sum[:])[:20] + ext
	full := filepath.Join(dir, fileName)
	if _, serr := os.Stat(full); serr != nil {
		if err := atomicWriteMode(full, data, 0o600); err != nil {
			writeJSON(w, 500, map[string]any{"error": err.Error()})
			return
		}
	}
	showName := strings.TrimSpace(filepath.Base(body.Name))
	if showName == "" || showName == "." {
		showName = fileName
	}
	writeJSON(w, 200, map[string]any{"ok": true, "path": fileName, "name": showName, "mime": mime, "size": len(data)})
}

// resolveUpload membaca file upload aman (nama file harus cocok pola hex.ext
// dan berada langsung di uploadsDir).
func resolveUpload(name string) (string, string, error) {
	base := filepath.Base(strings.TrimSpace(name))
	if base == "" || base != strings.TrimSpace(name) || strings.Contains(base, "..") {
		return "", "", errors.New("nama upload tidak valid")
	}
	ext := strings.ToLower(filepath.Ext(base))
	mime, ok := allowedImageExt[ext]
	if !ok {
		return "", "", errors.New("bukan file gambar yang didukung")
	}
	// Nama file upload selalu <hex20>.<ext>; tolak apa pun yang lain supaya
	// file lain di folder uploads tidak bisa dibaca lewat endpoint ini.
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	if len(stem) != 20 {
		return "", "", errors.New("nama upload tidak valid")
	}
	for _, c := range stem {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return "", "", errors.New("nama upload tidak valid")
		}
	}
	dir, err := uploadsDir()
	if err != nil {
		return "", "", err
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		realDir = dir
	}
	full := filepath.Join(realDir, base)
	// Tolak symlink: file upload harus file biasa langsung di uploadsDir.
	st, err := os.Lstat(full)
	if err != nil {
		return "", "", errors.New("gambar tidak ditemukan")
	}
	if !st.Mode().IsRegular() {
		return "", "", errors.New("nama upload tidak valid")
	}
	if !withinRoot(realDir, full) {
		return "", "", errors.New("nama upload tidak valid")
	}
	return full, mime, nil
}

// handleUploadFile: GET ?path=<file> → isi gambar (untuk pratinjau di UI).
func (s *webServer) handleUploadFile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, 405, map[string]any{"error": "metode tidak didukung — gunakan GET"})
		return
	}
	full, mime, err := resolveUpload(r.URL.Query().Get("path"))
	if err != nil {
		writeJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	b, err := os.ReadFile(full)
	if err != nil {
		writeJSON(w, 404, map[string]any{"error": "gambar tidak ditemukan"})
		return
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(b)
}

// imageParts menyiapkan bagian gambar untuk satu pesan user: [{mime, dataURL}].
func imageParts(uploads []Upload) []map[string]any {
	var parts []map[string]any
	for _, u := range uploads {
		full, mime, err := resolveUpload(u.Path)
		if err != nil {
			continue
		}
		b, err := os.ReadFile(full)
		if err != nil || len(b) == 0 {
			continue
		}
		parts = append(parts, map[string]any{
			"type": "image_url",
			"image_url": map[string]any{
				"url": "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(b),
			},
		})
	}
	return parts
}
