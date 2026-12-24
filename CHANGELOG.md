# Changelog

Format mengikuti [Keep a Changelog](https://keepachangelog.com/id/1.1.0/).

## [v0.1.0] — 2026-12-24

Coding agent untuk CFrouter yang berjalan sepenuhnya di perangkat pengguna.

### CLI & konfigurasi
- Mode: REPL (`cfcode`), headless satu tugas (`cfcode "tugas"` / `cfcode run`), `cfcode web`, `cfcode desktop`, `cfcode models`, `cfcode setup`, `cfcode config`, `cfcode version`.
- Flag: `-y/--yes`, `--full`, `-m/--model`, `--base`, `--port`, `--resume`.
- Env: `CFROUTER_API_KEY`, `CFROUTER_BASE_URL`, `CFCODE_MODEL`, `CFCODE_AUTO_APPROVE`, `CFCODE_FULL_ACCESS`, `CFCODE_WEB_TOKEN`, `CFCODE_ALLOW_REMOTE` (lihat `docs/config.md`).
- Config `~/.cfcode/config.json` (0600, ditulis atomik). Base URL default `https://api.cfrouter.com/v1`.
- REPL: `/help`, `/new`, `/model [id]`, `/models [filter]`, `/approve [on|off]`, `/compact`, `/context`, `/session`, `/exit`.

### Agent & tool
- 7 tool: `read_file`, `list_dir`, `grep`, `fetch_url` (read-only, auto) dan `write_file`, `edit_file`, `run_command` (minta izin).
- Sandbox workspace: path di luar workspace ditolak; mode Akses penuh (`--full` / `full_access`) mengizinkan dengan izin eksplisit.
- Streaming SSE, timeout & pembatalan (`/api/abort`, Ctrl+C), batas output perintah, sanitasi terminal output.
- Auto-compaction konteks (default `context_limit` 100000 token, ringkas saat ≥80%).
- Batas langkah per pesan (`max_turns`, default 200, rentang 1..1000) dan `context_limit` bisa diatur sendiri user di Web UI **Pengaturan**, `cfcode config set max_turns=...` / `context_limit=...`, atau `config.json`.
- Sesi tersimpan di `~/.cfcode/sessions/` (50 terakhir), rahasia diredaksi. Satu percakapan = satu file sesi: semua pesan berikutnya (Web UI, REPL, lanjut sesi) menimpa file yang sama; percakapan baru (Sesi baru / `/new`) membuat file baru.

### Web UI & PWA
- Sidebar: Sesi baru (Ctrl+K), Plugin, Tugas otomatis, Lainnya, daftar sesi dengan pencarian, Pengaturan.
- Komposer: pemilih model, chip workspace, tombol kirim/berhenti, meter konteks, dialog statistik & pemakaian token.
- Panel kanan: tab File dan Keluaran.
- Approval inline untuk tool yang mengubah file/menjalankan perintah; tampilan argumen lengkap.
- Render Markdown (blok kode + tombol Copy, tabel), tema terang/gelap mengikuti sistem atau pilihan di Pengaturan.
- Manajemen sesi: ganti nama, ekspor Markdown, hapus.
- PWA: `manifest.json`, service worker (`cfcode-shell`).

### Plugin
- Folder `~/.cfcode/plugins/<nama>/` berisi `plugin.json` dengan:
  - `commands` — perintah slash baru, mis. `/review`.
  - `skills` — file markdown yang disuntikkan ke system prompt selama plugin aktif.
  - `tools` — skrip yang diekspos sebagai tool `plugin_<plugin>_<tool>` (input lewat stdin, selalu minta izin).
- Plugin contoh bawaan `review` dibuat otomatis saat pertama jalan.
- Halaman Plugin: daftar plugin + toggle aktif/nonaktif, tombol Muat ulang, menu Tambah plugin:
  - **Jelajahi plugin lain** → membuka dokumentasi plugin di GitHub.
  - **Buat plugin Anda** → input nama opsional lalu membuat folder plugin lengkap: `plugin.json` (command `/halo`, skill, tool), `gaya.md`, `echo.py`, `README.md`.
- API: `GET /api/plugins`, `POST /api/plugins/toggle`, `POST /api/plugins/scaffold` (body opsional `{"name":"..."}`).
- Dokumentasi: `docs/plugins.md`.

### Tugas otomatis
- Halaman Tugas otomatis: buat, jeda/lanjutkan, hapus, tab Aktif/Dijeda/Selesai/Semua, 8 template rekomendasi.
- Disimpan di `~/.cfcode/automations.json`; scheduler berjalan selama `cfcode web` hidup; opsi izin mengubah file per tugas.
- API: `GET/POST /api/automations`, `/api/automations/update`, `/api/automations/delete`.

### Desktop app (Electron)
- Windows: `cfcode-setup-windows-x64.exe` (NSIS, shortcut Desktop + Start Menu, uninstaller).
- macOS: `cfcode-macos-arm64.zip` / `cfcode-macos-x64.zip` (cfcode.app).
- Linux: `cfcode-linux-amd64.deb` / `cfcode-linux-x86_64.AppImage`.
- Splash screen, pemilih folder kerja, auto-update (Windows NSIS & Linux AppImage), palet mengikuti tema sistem.

### Keamanan
- Web UI/API hanya loopback, token sesi acak (`X-Cfcode-Token` atau cookie `HttpOnly; SameSite=Strict`), validasi Host/Origin/Sec-Fetch-Site, wajib `Content-Type: application/json`, CSP, `X-Frame-Options: DENY`, batas ukuran body.
- `fetch_url` menolak alamat loopback/privat/link-local/metadata (IPv4 & IPv6, termasuk IPv4-mapped/6to4/Teredo/NAT64).
- Tool mutating + jaringan selalu minta izin; headless tanpa `-y` menolak otomatis.
- Sub-proses tidak mewarisi token/API key; rahasia diredaksi di sesi & error.
- Installer memverifikasi `SHA256SUMS` dan menulis file secara atomik.
- Electron: `contextIsolation`, `nodeIntegration:false`, `sandbox:true`, guard navigasi, permission handler menolak semua.

### Branding & distribusi
- Wordmark `cfcode` memakai Instrument Serif (font di-embed lokal, sama dengan wordmark landing cfrouter.com); splash desktop serif.
- Palet mengikuti cfrouter.com: terang `#f7f4ec` + tinta `#141414` + aksen ember `#ff6b00`; gelap `#0a0a0a` + teks `#fafafa` + `#ff6b00`.
- 7 binary CLI (`cfcode-<os>-<arch>[.exe]`) + 5 artefak desktop + `SHA256SUMS`; rilis GitHub tag `v0.1.0`.
- Android (Termux): `cfcode-android-arm64` — resolver DNS via `/dev/socket/dnsproxyd` (resnsend) dengan fallback `$PREFIX/etc/resolv.conf`, CA root `$PREFIX/etc/tls/cert.pem`, fallback shell `sh`, `TMPDIR=$PREFIX/tmp`; `install.sh` mendeteksi Termux.
