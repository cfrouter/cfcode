# Changelog

Format mengikuti [Keep a Changelog](https://keepachangelog.com/id/1.1.0/).

## [v0.2.3] — 2026-12-28

### Audit lanjutan v0.2.3
- `@file` mention: tanda baca di ujung (`@a.txt,` / `@a.txt.`) tidak lagi menggagalkan lookup/ekspansi.
- Cache `/api/files/index` juga berlaku untuk workspace kosong.
- Output `!perintah` dipotong di batas rune UTF-8 yang valid.
- Mode rencana otomatis mati saat sesi baru (`/new`) — session boundary seperti Step-Code.
- Tab Models: pesan error jelas bila daftar model gagal dimuat.
- Perintah `/hotkeys` (daftar pintasan keyboard) + tercantum di `/help`.
- CLI: `cfcode -c` (lanjutkan sesi terakhir) dan `cfcode -r` (pilih sesi dari daftar) — setara Step-Code.
- Electron: `crashReporter.start({ uploadToServer: false })` — dump crash tersimpan lokal di userData/Crashpad.


### Perbaikan audit v0.2.3
- `POST /api/permission-mode` (`ask|approve|full`) — set mode izin sekaligus mencabut `approve_always` sesi; pill & Settings memakai ini (mode Ask kini benar-benar meminta konfirmasi).
- `/goal` dan `/init` ditolak dengan pesan jelas saat masih ada turn berjalan (tidak lagi memasang pill goal tanpa turn).
- Deteksi selesai goal hanya dari baris terakhir yang persis `GOAL SELESAI` (tidak lagi cocok dari kutipan kalimat).
- `!perintah` berisiko (`rm -rf`, `sudo`, `dd`, `mkfs`, `shutdown`, …) wajib konfirmasi (`need_confirm` → dialog); `/api/shell` menolak 400 tanpa `confirm:true`.
- `/api/files/index` di-cache 5 detik per workspace (tidak walk ulang tiap ketikan); mention `@` menerima karakter path lebih luas.
- **Antrean pesan**: mengirim saat turn berjalan kini masuk antrean (maks 20) dan otomatis dikirim setelah turn selesai.
- Settings: tombol "Pengaturan cepat" membuka modal lama (API key dsb); tab Subagents menampilkan backend dari `/api/backends` (status tersedia/belum + cara pasang).


### Pengaturan gaya Step-Code
- Halaman **Pengaturan** baru dengan tab: Umum, Model, Tampilan, Chat diarsipkan, Migrasi data, Plugin, Konektor, Skills, Subagent, Server, Statistik pemakaian, Paket & kuota.
- Label mode izin mengikuti Step-Code: **Ask / Approve for Me / Full Access** (Shift+Tab atau pill di dock).
- **Chat diarsipkan**: tombol ▤ di daftar sesi; daftar arsip di Pengaturan dengan Pulihkan/Hapus.
- **Migrasi data**: ekspor/impor pengaturan (tanpa API key), prompt tersimpan, dan daftar arsip dalam satu file JSON.
- Statistik pemakaian memakai `/api/usage` (hari ini, 7 hari, total, top model); Paket & kuota membuka modal Profil.
- Server menampilkan daftar MCP dari Konektor; Skills menampilkan plugin yang punya skill.


### Ditambahkan (dipengaruhi Step-Code)
- `!perintah` di komposer: menjalankan shell langsung (`POST /api/shell`) dan melampirkan output-nya ke pesan berikutnya.
- `@file` mention dengan saran otomatis (`GET /api/files/index`) — maks 3 file, 12 KB per file, isi file diekspansi ke prompt.
- `/goal <objektif>`: agent bekerja otomatis lintas putaran sampai menulis `GOAL SELESAI` (maks 12 putaran, bisa dihentikan; pill timer live di dock).
- Mode izin 3 tingkat ala Step-Code: Tanya → Otomatis → Penuh, diputar lewat Shift+Tab atau pill mode di dock.
- `/init` (menulis AGENTS.md untuk proyek) dan `/status` (ringkasan model, versi, workspace, mode, konteks, goal).

## [v0.2.2] — 2026-12-28

### Ditambahkan
- **Mode rencana**: tombol `Rencana` di dock komposer (`POST /api/plan-mode`) — agent hanya boleh memakai tool baca; `write_file`/`edit_file`/`run_command`/`fetch_url` diblokir di approver (bukan cuma di prompt) dan system prompt meminta rencana langkah.
- Aturan proyek: `AGENTS.md` (atau `CFCODE.md`) di root workspace otomatis masuk ke system prompt tiap turn (maks 16 KB per file; file biner/terlalu besar dilewati).
- Pratinjau diff di kartu persetujuan untuk `write_file`/`edit_file`: baris `+`/`-` dengan konteks sebelum menekan Izinkan.
- Perintah bawaan Web UI di komposer: `/help`, `/new`, `/compact`, `/context`, `/export`, `/prompt [nama]`, `/simpan <nama> <isi>`, `/model <id>`; prompt tersimpan di perangkat.
- Endpoint `POST /api/compact` untuk meringkas riwayat percakapan saat idle.
- Notifikasi desktop: saat tugas selesai atau butuh persetujuan ketika jendela tidak fokus (izin `notifications` di Electron).
- Tray desktop: menutup jendela menyembunyikan ke tray (server lokal, connector, tugas otomatis tetap hidup); menu tray Buka cfcode, Jendela baru, Jalankan saat login (autostart), Tutup jendela ke tray, Periksa pembaruan…, Keluar.

### Diperbaiki
- Server lokal tidak lagi yatim saat main process Electron mati mendadak: stdin anak dijadikan pipe dan `cfcode web` (CFCODE_DESKTOP=1) keluar saat stdin EOF; plus handler `uncaughtException`/`unhandledRejection` di main.
- Pindah kepemilikan connector Telegram/Discord antar jendela tanpa restart server (endpoint `POST /api/connectors/active`) — jendela tersisa tidak reload & turn yang jalan tidak ikut mati.
- Handler IPC (`cfcode:*`) memvalidasi origin `senderFrame` sebelum melayani.
- Windows: aplikasi berjalan `asInvoker` (tidak lagi selalu minta UAC/administrator).
- Menu: tambah Tampilan (zoom in/out/reset, layar penuh, muat ulang), Edit lengkap (undo/redo/cut), peran menu macOS (about/hideOthers/unhide) + handler `activate`, menu Bantuan (dokumentasi, lapor masalah).
- Batas 2 jendela kini memberi tahu saat dibuka dari menu/tray; `window.json` tidak disimpan saat jendela minimize; update `.deb` menampilkan perintah `sudo dpkg -i` (salin/buka folder) alih-alih membuka archive manager.

### Web UI & desktop
- Perbaiki teks modal Profil yang keluar dari kotak (masked key, tautan alasan, nama model, path diagnostik) pada layar sempit atau teks panjang: semua baris kini boleh membungkus dan menyusut di dalam kartu.
- Perbaiki footer modal Profil (tombol Periksa pembaruan / Buka folder workspace / Tampilkan di folder / Segarkan / Tutup) yang keluar dari kartu di layar sempit: tombol kini dikelompokkan dan boleh turun baris.
- Wordmark `cfcode` mengikuti wordmark `cfrouter`: huruf sans medium lowercase dengan tracking rapat dan kotak ember kecil di baseline — diterapkan pada sidebar Web UI, splash desktop, dan judul section cfcode di landing cfrouter.com.
- Desktop: server lokal tidak lagi tertinggal berjalan setelah jendela ditutup atau aplikasi keluar saat restart server/pindah folder/pemulihan berjalan.
- Desktop: posisi jendela yang tersimpan di monitor yang sudah dicabut atau di luar layar dipusatkan ke layar utama (jendela tidak lagi terbuka tak terlihat).
- Desktop: pilihan folder kerja saat restart berjalan kini antre dan diterapkan; `workspace.json` hanya ditulis bila server benar-benar pindah folder.
- Desktop: pemulihan server otomatis mencoba ulang hingga 3 kali dengan jeda bertambah, lalu menampilkan pesan gagal yang jelas.
- Desktop: jendela memuat ulang sendiri bila proses render mati atau UI gagal dimuat.
- Desktop: installer yang sudah terunduh dan terverifikasi dipakai ulang saat memeriksa pembaruan (tidak mengunduh ulang); kegagalan membuka installer kini dilaporkan, bukan diam.
- Desktop: membuka `cfcode-desktop <folder>` saat aplikasi sudah berjalan memakai folder itu untuk sesi aktif.
- Desktop: dua jendela kini saling melihat perubahan pengaturan dari `config.json` tanpa perlu restart.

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
