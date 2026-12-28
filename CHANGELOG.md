# Changelog

Format mengikuti [Keep a Changelog](https://keepachangelog.com/id/1.1.0/).

## [v0.2.1] — 2026-12-28

### Keamanan
- Pembacaan file di luar workspace memerlukan grant path-bound sekali pakai dan berumur pendek; parameter konfirmasi dari klien tidak lagi menjadi otorisasi.
- Tambah endpoint Undo untuk `write_file`/`edit_file` dengan snapshot in-memory, batas ukuran, dan verifikasi hash sebelum pemulihan.
- Tambah perlindungan atas replay grant/Undo, path mismatch, serta penolakan Undo bila isi file berubah setelah operasi.

### Web UI & desktop
- Tambah aksi Undo pada kartu hasil tool yang berhasil mengubah file.
- Tambah diagnostik desktop (versi app/server, workspace, status, lokasi log), salin laporan, serta restart server dengan konfirmasi.
- Desktop menampilkan status server lokal yang berhenti dan mencoba recovery otomatis.
- Tambah regresi E2E untuk diagnostik desktop.

### Rilis & dependency
- Perbaiki lockfile Electron untuk mengunci `chromium-pickle-js` ke versi yang tersedia (0.2.0); `npm ci` dan audit dependency lolos.

## [v0.1.0] — 2026-12-24

Rilis awal cfcode: coding agent CFrouter lokal dengan CLI, Web UI/PWA, tool, plugin, automation, connector, serta desktop Electron untuk Windows, macOS, Linux dan Android/Termux CLI.
