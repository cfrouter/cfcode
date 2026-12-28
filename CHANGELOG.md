# Changelog

Format mengikuti [Keep a Changelog](https://keepachangelog.com/id/1.1.0/).

## [v0.2.2] — 2026-12-28

### Web UI & desktop
- Perbaiki teks modal Profil yang keluar dari kotak (masked key, tautan alasan, nama model, path diagnostik) pada layar sempit atau teks panjang: semua baris kini boleh membungkus dan menyusut di dalam kartu.
- Perbaiki footer modal Profil (tombol Periksa pembaruan / Buka folder workspace / Tampilkan di folder / Segarkan / Tutup) yang keluar dari kartu di layar sempit: tombol kini dikelompokkan dan boleh turun baris.
- Wordmark `cfcode` mengikuti wordmark `cfrouter`: huruf sans medium lowercase dengan tracking rapat dan kotak ember kecil di baseline — diterapkan pada sidebar Web UI, splash desktop, dan judul section cfcode di landing cfrouter.com.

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

### Perbaikan
- Connector Telegram/Discord tidak lagi mewarisi `auto_approve` global (tool mutating dari chat selalu ditolak); token bot disamarkan dari log; riwayat 40 pesan tidak memutus pasangan tool call; pratinjau live memakai rune.
- Desktop: recovery otomatis tetap bekerja setelah crash berulang; restart bersamaan tidak memicu server ganda; timer recovery dibatalkan saat jendela ditutup; port sesi tidak saling menimpa; error spawn dilaporkan cepat; diagnostik tidak lagi memotong log server.
- Undo: `undo_id` ikut tersimpan di riwayat tool call; snapshot dibatasi 16 entri; `write_file` ke file >8 MiB tetap berjalan tanpa Undo.
- MCP: rute tool memakai nama lengkap (server dengan prefix serupa tidak tertukar); hasil refresh usang tidak menimpa cache baru.
- Automations: kegagalan simpan dilaporkan; error agent dan error simpan sesi digabung.
- Streaming: `[DONE]` tanpa jawaban dianggap error; respons non-stream mengisi ID/Type tool call.
- Web UI: catatan pemakaian tidak tertinggal di "Memuat…", diagnostik desktop tidak terhapus saat pemakaian tidak tersedia; placeholder markdown Telegram aman untuk >31 blok kode.

## [v0.1.0] — 2026-12-24

Rilis awal cfcode: coding agent CFrouter lokal dengan CLI, Web UI/PWA, tool, plugin, automation, connector, serta desktop Electron untuk Windows, macOS, Linux dan Android/Termux CLI.
