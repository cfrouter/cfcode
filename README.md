![cfcode](assets/banner.png)

# cfcode

[![Release](https://img.shields.io/github/v/release/cfrouter/cfcode?label=release&color=ff6b00)](https://github.com/cfrouter/cfcode/releases/latest)
[![Downloads](https://img.shields.io/github/downloads/cfrouter/cfcode/total?label=downloads&color=ff6b00)](https://github.com/cfrouter/cfcode/releases)
[![License](https://img.shields.io/github/license/cfrouter/cfcode?label=license&color=ff6b00)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.23%2B-00ADD8?logo=go&logoColor=white)](https://go.dev)
[![Electron](https://img.shields.io/badge/desktop-Electron%2045-47848F?logo=electron&logoColor=white)](desktop/)
[![Platform](https://img.shields.io/badge/platform-Windows%20%7C%20macOS%20%7C%20Linux%20%7C%20Android%20(Termux)-ff6b00)](#install--desktop-app)

**Coding agent untuk CFrouter** — satu binary Go (CLI + Web UI/PWA) untuk seluruh alur kerja: baca kode, ubah file, jalankan perintah, dan kelola sesi. Seluruh proses berjalan di perangkat pengguna: file, perintah shell, dan riwayat sesi tidak pernah meninggalkan komputer. Server CFrouter hanya menerima permintaan standar `/v1/chat/completions` dan `/v1/models`.

- Base URL default `https://api.cfrouter.com/v1` (alternatif `https://api.cfrouter.my.id/v1`)
- **Sandbox workspace** (default): setiap tool dibatasi pada direktori kerja; path `~`, path absolut di luar workspace, dan symlink yang keluar workspace ditolak
- **Mode Akses penuh** (opsional, `--full` / `full_access` / saklar di aplikasi): path di luar workspace diizinkan; tool baca di luar workspace tetap meminta izin, tool tulis dan perintah selalu meminta izin (kecuali mode auto-approve)
- Tool yang mengubah file, menjalankan perintah, atau mengakses jaringan (`write_file`, `edit_file`, `run_command`, `fetch_url`) selalu meminta izin
- Web UI lokal: hanya loopback, token sesi acak, cookie `HttpOnly` dengan `SameSite=Strict`
- Sidebar Web UI: **Plugin** (aktif/nonaktif plugin, tambah/buat plugin), **Tugas otomatis** (tugas terjadwal yang berjalan selama `cfcode web` aktif; disimpan di `~/.cfcode/automations.json`), **Lainnya** (Jelajahi plugin lain · Buat plugin Anda)

---

## Install — Desktop App

| Platform | File | Cara |
| --- | --- | --- |
| Android (Termux) | `cfcode-android-arm64` | Lihat [Android (Termux)](#android-termux--tanpa-root) di bawah — CLI + Web UI, tanpa root |
| Windows 10/11 x64 | `cfcode-setup-windows-x64.exe` | Installer per-user (tanpa elevasi → tombol **Run anyway** tersedia di SmartScreen), auto-launch setelah selesai; aplikasi berjalan sebagai user biasa (`asInvoker`, tanpa UAC — jalankan sebagai administrator hanya bila perlu); shortcut Desktop & Start Menu, ada uninstaller |
| macOS Apple Silicon | `cfcode-macos-arm64.zip` | Unzip → pindahkan `cfcode.app` ke Applications |
| macOS Intel | `cfcode-macos-x64.zip` | Sama seperti di atas |
| Linux x64 | `cfcode-linux-amd64.deb` / `cfcode-linux-x86_64.AppImage` | `sudo dpkg -i …deb` atau `chmod +x …AppImage && ./…AppImage` |

> Installer belum di-code-sign (tanpa sertifikat code signing). Ini terpisah dari tanda tangan Ed25519 atas `SHA256SUMS`. Windows: *More info → Run anyway*; macOS: klik kanan `cfcode.app` → *Open*.

Di dalam aplikasi: masukkan API key CFrouter (`sk-...`) di **Pengaturan**; daftar model diambil otomatis dari `base_url`.

**Tray & background**: menutup jendela (✕) menyembunyikan aplikasi ke tray — server lokal, connector Telegram/Discord, dan tugas otomatis tetap berjalan. Menu tray: **Buka cfcode**, **Jendela baru**, **Jalankan saat login** (autostart), **Tutup jendela ke tray** (bisa dimatikan), **Periksa pembaruan…**, **Keluar** (benar-benar berhenti). Notifikasi desktop muncul saat tugas selesai atau butuh persetujuan ketika jendela tidak fokus.

**Profil & pemakaian**: tombol **Profil** di sidebar (atau menu `cfcode → Profil & pemakaian`) menampilkan key termask, bar kuota (terpakai/total, %, sisa, reset), pemakaian hari ini & 7 hari, serta model teratas. Data diambil dari API portal produksi `https://cfrouter.com/usage/api/all` memakai API key produksi (key `.fun`/non-produksi akan menampilkan "tidak tersedia").

**Desktop**: ukuran/posisi jendela diingat, menu **Tentang cfcode**, buka folder workspace dari modal Profil, argumen folder (`cfcode-desktop /path/kerja`), log main process di `userData/cfcode-main.log`, dan pembaruan ditanya dulu sebelum diunduh. Modal Profil juga menyediakan diagnostik (versi app/server, workspace, status server, lokasi log), salin laporan, dan restart server lokal dengan konfirmasi. Bila server lokal berhenti mendadak, aplikasi menampilkan status dan mencoba recovery otomatis. **2 sesi**: menu `cfcode → Jendela baru (sesi baru)` (Ctrl+Shift+N) membuka jendela kedua dengan server & percakapan terpisah (maksimal 2); meluncurkan aplikasi lagi saat sudah terbuka juga membuka sesi baru.

**Connectors** (sidebar → Connectors): hubungkan **Telegram bot** (token BotFather + daftar Chat ID yang diizinkan), **Discord bot** (token bot + Channel ID/User ID yang diizinkan; gateway WebSocket), dan **MCP servers** (name + command + args; tool muncul sebagai `mcp_<server>_<tool>` dan selalu butuh persetujuan). Pesan masuk dari Telegram/Discord dijalankan lewat agent yang sama; tool mutating ditolak otomatis (harus disetujui di cfcode). Semua konfigurasi di `~/.cfcode/connectors.json` (0600). Bot hanya melayani chat/channel/user yang ada di allowlist.

**Pairing Telegram**: isi token lalu Simpan (Chat ID boleh kosong). Kirim pesan ke bot — bot membalas `Chat ID Anda <id>`. Chat ID itu muncul sebagai tombol di halaman Connectors (klik untuk menambah ke allowlist) lalu klik **Simpan connectors**. Selama allowlist kosong, agent tidak dijalankan (hanya balasan pairing). Bot memakai polling (`getUpdates`), offset disimpan di `~/.cfcode/telegram-offset.json`, dan menghapus webhook otomatis bila ada.

Perilaku bot Telegram: indikator `mengetik` selama agent bekerja; jawaban mengalir dalam satu pesan yang di-edit (live) lalu diformat **HTML Telegram** (`<b>`, `<i>`, `<code>`, `<pre>`, link); fallback teks polos bila Telegram menolak HTML. Pertanyaan berikutnya di chat yang sama melanjutkan percakapan (riwayat per chat, maks 40 pesan); `/new` atau `/reset` memulai percakapan baru. Satu chat diproses satu per satu — pesan yang dikirim saat masih memproses dibalas "Masih memproses pesan sebelumnya". Tool mutating (termasuk MCP) tetap ditolak di connector dan harus disetujui di cfcode.

Perilaku bot Discord: sama seperti Telegram — indikator mengetik, jawaban mengalir dalam satu pesan yang di-edit lalu final, riwayat per channel (maks 40 pesan, `/new` / `/reset`), dedupe berdasarkan message ID (reconnect/resume tidak memproses ulang), jawaban panjang dipecah per baris <= 1900 karakter, dan agent berjalan paralel sehingga gateway/heartbeat tidak terblokir. Channel ID / User ID wajib diisi (allowlist).

### Pembaruan (auto-update)

- **Di dalam app (semua desktop)**: aplikasi memeriksa rilis terbaru saat dibuka dan tiap 4 jam. Kalau ada versi baru, **banner di sidebar** menampilkan versi + tombol **Unduh** dengan progress %; setelah selesai tombol berubah jadi **Restart & pasang** (Windows/AppImage) atau **Buka installer** (`.deb`/macOS). Menu `cfcode → Periksa pembaruan…` dan tombol **Periksa pembaruan** di modal Profil memicu cek manual.
- **Windows (`cfcode-setup-windows-x64.exe`)** dan **Linux AppImage**: unduh + pasang lewat electron-updater (auto-update).
- **Linux `.deb`** dan **macOS** (belum ditandatangani): banner tetap muncul; tombol Unduh mengunduh installer/zip ke `~/Downloads/cfcode-updates` (dengan progress), lalu "Buka installer" membuka file tersebut untuk dipasang.
- CLI (`install.sh` / `install.ps1`) tidak memiliki auto-update; jalankan installer kembali untuk versi baru.

## Install — CLI

```sh
# Linux & macOS (checksum diverifikasi otomatis)
curl -fsSL https://raw.githubusercontent.com/cfrouter/cfcode/main/install.sh | sh
```

```powershell
# Windows (PowerShell)
irm https://raw.githubusercontent.com/cfrouter/cfcode/main/install.ps1 | iex
```

Pin versi: `curl -fsSL https://raw.githubusercontent.com/cfrouter/cfcode/main/install.sh | CFCODE_VERSION=v0.2.2 sh`. Setiap rilis harus menyertakan `SHA256SUMS` dan tanda tangan Ed25519 `SHA256SUMS.sig` (workflow rilis gagal jika `RELEASE_SIGNING_KEY` tidak tersedia). Installer CLI selalu mencocokkan hash; tanda tangan diperiksa bila `SHA256SUMS.sig` tersedia dan `openssl` terpasang. Jalur updater manual Electron menolak lanjut jika manifest/checksum/signature hilang atau tanda tangan tidak valid.

### Android (Termux) — tanpa root

Unduh binary `cfcode-android-arm64` dari halaman [Releases](https://github.com/cfrouter/cfcode/releases):

```sh
pkg install curl resolv-conf
curl -fsSL -o cfcode https://github.com/cfrouter/cfcode/releases/latest/download/cfcode-android-arm64
curl -fsSL -o SHA256SUMS https://github.com/cfrouter/cfcode/releases/latest/download/SHA256SUMS
grep ' cfcode-android-arm64$' SHA256SUMS | sed 's#  cfcode-android-arm64$#  cfcode#' | sha256sum -c -
chmod +x cfcode && mv cfcode "$PREFIX/bin/cfcode"

cfcode setup        # simpan API key CFrouter
cfcode models       # cek koneksi + daftar model
cfcode web --port 8717   # buka Web UI di browser HP: http://127.0.0.1:8717/?t=<token>
```

Catatan Termux:
- Android tidak punya `/etc/resolv.conf` — cfcode otomatis memakai resolver sistem Android lewat `/dev/socket/dnsproxyd` (sama seperti aplikasi lain), dengan fallback ke nameserver di `$PREFIX/etc/resolv.conf` (paket `resolv-conf`).
- CA root memakai `$PREFIX/etc/tls/cert.pem` (paket `ca-certificates`, biasanya sudah terpasang).
- `run_command` memakai `bash` bila ada, fallback ke `sh` (Android tidak selalu punya bash).
- Workspace = direktori saat `cfcode` dijalankan; beri izin penyimpanan Termux (`termux-setup-storage`) untuk bekerja di file di luar home Termux.
- Tanpa root, `cfcode` tidak bisa menjalankan perintah Android di luar sandbox Termux (proot/chroot tetap butuh paket tambahan).

## Penggunaan

```sh
cfcode setup                      # simpan base URL + API key + model
cfcode "jelaskan struktur project ini"
cfcode                             # sesi interaktif (REPL)
cfcode web --port 8717             # Web UI lokal (URL + token dicetak)
cfcode desktop                     # Web UI dalam jendela aplikasi
cfcode models [filter]             # daftar model
```

| Perintah | Fungsi |
| --- | --- |
| `cfcode` | REPL interaktif (workspace = direktori kerja saat ini) |
| `cfcode "task"` | headless satu tugas |
| `cfcode -y "task"` | headless + auto-approve semua tool (hati-hati) |
| `cfcode web [--port 8717]` | Web UI lokal, loopback saja |
| `cfcode desktop` | Web UI dalam jendela aplikasi |
| `cfcode models [filter]` | daftar model dari CFrouter |
| `cfcode setup` | simpan API key / base URL / model |
| `cfcode config` / `config set k=v` | lihat / ubah konfigurasi |
| `cfcode doctor [--json]` | periksa kesehatan config, workspace, sesi, plugin, backend (exit 1 bila ada `gagal`) |
| `cfcode -m <model>` `--base <url>` | override per sesi |
| `cfcode --resume <nama\|prefix>` | lanjutkan sesi tersimpan di REPL |
| `cfcode -c` / `cfcode -r` | lanjutkan sesi terakhir / pilih sesi dari daftar |

Perintah REPL: `/help`, `/new`, `/model [id]`, `/models [filter]`, `/approve [on|off]`, `/compact`, `/context`, `/session`, `/ultracode on|off|status`, `/checkpoints`, `/undo [id] [files]`, `/exit`.

Perintah Web UI (ketik di komposer): `/help`, `/new`, `/compact` (ringkas riwayat sekarang), `/context`, `/export` (unduh sesi `.md`), `/model <id>`, `/prompt` (daftar prompt tersimpan), `/prompt <nama>` (muat ke input), `/simpan <nama> <isi>` (simpan prompt di perangkat), `/hotkeys`, `/undo`, `/checkpoints`, `/restore <id>`, `/ultracode on|off|status`, plus perintah dari plugin.

**Pengaturan** (gaya Step-Code): tombol gear di sidebar membuka halaman Pengaturan bertab Umum · Model · Tampilan · Chat diarsipkan · Migrasi data · Plugin · Konektor · Skills · Subagent · Server · Statistik pemakaian · Paket & kuota. Mode izin memakai nama **Ask / Approve for Me / Full Access**. Chat bisa diarsipkan (tombol ▤) dan dipulihkan; pengaturan bisa diekspor/impor sebagai JSON.

**Panel Git**: panel kanan punya tab **Git** — status perubahan, diff per file (termasuk file baru), Stage/Unstage, dan commit. Settings → Connectors punya tombol **Impor MCP dari Claude/Codex** (`~/.claude.json` / `~/.codex/config.toml`).

**Lampiran gambar (vision)**: lampirkan gambar lewat tombol + → **Lampirkan gambar**, tempel (Ctrl+V), atau seret ke jendela (maks 4 gambar, PNG/JPG/WEBP/GIF, 6 MB; gambar besar diperkecil otomatis ke 1568 px). Bisa kirim gambar saja tanpa teks. Gambar dikirim ke model sebagai content multi-part (`text` + `image_url` data URL). Kalau model/gateway menolak format itu (HTTP 400), permintaan otomatis diulang sekali tanpa gambar dan UI memberi peringatan. File disimpan di `~/.cfcode/uploads/` (0600).

**Subagent & Ultracode**: tool bawaan `subagent` menjalankan agent cfcode kedua dengan konteks terisolasi — jenis `scout`/`planner`/`reviewer` (read-only) dan `worker` (boleh ubah file). Beberapa pemanggilan dalam satu jawaban berjalan paralel (maks 4 sekaligus, blok `subagent:<jenis>#2` dst.). Tombol **Ultracode** di dock komposer (atau `/ultracode on|off|status`) menambahkan panduan orkestrasi multi-agent ke system prompt; awalan `ultracode: <tugas>` mengaktifkannya untuk satu turn saja.

**Checkpoint sesi**: setiap pesan user membuat checkpoint otomatis (riwayat + snapshot file yang diubah). Tombol **Undo** di dock komposer, atau `/undo` / `/checkpoints` / `/restore <id>`, memulihkan percakapan (dan opsional file) ke kondisi sebelum turn tersebut. Maks 20 checkpoint per sesi di `~/.cfcode/checkpoints/`.

**Antrean pesan**: pesan yang dikirim saat turn berjalan diantrikan (maks 20) dan dikirim otomatis setelah turn selesai. `!perintah` berisiko (`rm -rf`, `sudo`, `dd`, …) meminta konfirmasi dulu.

**Shortcut ala Step-Code**: `!perintah` menjalankan shell dan melampirkan output ke pesan berikutnya; `@nama-file` mereferensikan file proyek (saran otomatis, maks 3 file); `/goal <objektif>` membiarkan agent bekerja otomatis sampai menulis `GOAL SELESAI`; `/init` menulis `AGENTS.md`; `/status` merangkum sesi; **Shift+Tab** memutar mode izin Tanya → Otomatis → Penuh.

**Mode rencana**: tombol `Rencana` di dock komposer (atau `POST /api/plan-mode`) membuat agent hanya membaca dan menyusun rencana — tool yang mengubah file/menjalankan perintah diblokir di approver selama mode aktif.

**Aturan proyek**: taruh `AGENTS.md` (standar industri) atau `CFCODE.md` di root workspace — isinya otomatis masuk ke system prompt tiap turn (maks 16 KB per file, file biner/terlalu besar dilewati). Contoh isi: perintah build/test, gaya kode, hal yang dilarang.

Env: `CFROUTER_API_KEY`, `CFROUTER_BASE_URL`, `CFCODE_MODEL`, `CFCODE_AUTO_APPROVE=1`, `CFCODE_FULL_ACCESS=1` (lengkapnya di [docs/config.md](docs/config.md)). Config file: `~/.cfcode/config.json` (0600, ditulis atomik). Sesi: `~/.cfcode/sessions/` (50 terakhir, rahasia disamarkan).

## Tool

| Tool | Izin | Keterangan |
| --- | --- | --- |
| `read_file` | auto | baca file di dalam workspace (maks 5 MB, baris 1-indexed) |
| `list_dir` | auto | daftar isi direktori workspace |
| `grep` | auto | regex RE2 di file workspace (maks 200 hasil) |
| `write_file` | **minta izin** | tulis atomik (temp + rename, mode lama dipertahankan) |
| `edit_file` | **minta izin** | ganti string persis, atomik |
| `run_command` | **minta izin** | shell di workspace, timeout 120 s default, kill process group |
| `fetch_url` | **minta izin** | HTTP GET publik saja; loopback/privat/metadata diblokir |
| `subagent` | **minta izin** | jalankan subagent cfcode terisolasi (scout/planner/worker/reviewer) |

Kartu persetujuan menampilkan argumen penting secara utuh (command, path, isi file: preview awal + ekor + jumlah byte). Untuk `write_file`/`edit_file`, kartu juga menampilkan **pratinjau diff** (`+`/`-` per baris) sebelum Anda menekan Izinkan.

**Konteks & batas**: `context_limit` (default 100000 token, perkiraan 1 token ≈ 4 byte) dan `max_turns` (default 200, rentang 1..1000) bisa diubah di Web UI **Pengaturan**, lewat `cfcode config set context_limit=...` / `max_turns=...`, atau file `config.json`. Saat perkiraan token mencapai 80%, cfcode otomatis meringkas pesan lama (system prompt tetap) dan mengirim `warn` + event `context`. Web UI menampilkan meter konteks di dock komposer (`#ctxMeter`) dan tombol kirim berubah menjadi **Berhenti** (memanggil `POST /api/abort`) saat agent bekerja. Sesi dapat diganti nama, diekspor ke Markdown, atau dihapus dari daftar sesi (ikon ✎ ⤓ ✕ saat hover). Hasil `write_file`/`edit_file` yang berhasil punya tombol **Undo perubahan** (snapshot in-memory 30 menit, sekali pakai; dibatalkan bila file sudah berubah). Panel Files dapat membuka file/folder di luar workspace setelah konfirmasi (grant sekali pakai, berlaku 60 detik).

## Keamanan

- Web UI/API: hanya bind loopback (`--addr` non-loopback ditolak kecuali `CFCODE_ALLOW_REMOTE=1`), wajib token sesi acak (cookie `HttpOnly; SameSite=Strict` atau header `X-Cfcode-Token`), validasi `Host`, `Origin`, `Sec-Fetch-Site`, wajib `Content-Type: application/json`, body dibatasi, CSP + `X-Frame-Options: DENY`.
- Agent: read-only tool dibatasi workspace; tool mutating + fetch_url butuh izin; prompt system menandai isi file/web sebagai data, bukan instruksi; pesan error & sesi diredaksi dari pola API key.
- Electron: `contextIsolation`, `nodeIntegration:false`, `sandbox:true`, `will-navigate` guard, permission handler hanya mengizinkan `clipboard-sanitized-write` (tombol Salin kode) dan `notifications` (notifikasi selesai/approval), binary diambil dari `resources` (tidak dari `PATH`).
- Integritas rilis: workflow gagal tanpa `RELEASE_SIGNING_KEY` dan harus memublikasikan `SHA256SUMS` + tanda tangan Ed25519 `SHA256SUMS.sig`. Installer CLI memverifikasi checksum dan memverifikasi tanda tangan bila file signature serta `openssl` tersedia. Jalur updater manual Electron (Linux `.deb`/macOS) menolak lanjut jika manifest, signature, atau checksum aset tidak ada, dan wajib memverifikasi signature memakai kunci publik yang dibundel. Workflow mem-pin izin minimal dan menolak dispatch dari branch selain `main`. Di Linux, tool file memakai rantai `openat`+`O_NOFOLLOW` (anti-TOCTOU symlink).

### Backend eksternal (opsional)

Chip **Pi** menjalankan CLI agent lain sebagai sub-proses paralel. Penting: CLI tersebut berjalan dengan kebijakan sandbox/approval-nya sendiri, artinya:

- ia bisa mengubah file dan menjalankan perintah **tanpa** persetujuan tambahan dari cfcode;
- ia menyimpan transkripnya sendiri di direktori CLI-nya tanpa redaksi cfcode;
- gunakan hanya di folder/agent yang tepercaya.

Lapor temuan keamanan: [SECURITY.md](SECURITY.md).

## Build sendiri

```sh
# CLI (7 target, termasuk Android/Termux arm64)
./scripts/build-cli.sh   # versi diambil dari file VERSION

# Desktop (Electron: Windows NSIS + macOS .app zip + Linux deb/AppImage)
cd desktop && npm install
./build_cfgs.sh linux      # atau: win | mac | mac-x64 | all (VER dari ../VERSION)
```

Prasyarat build desktop di Linux: Go 1.23+, Node 22+, `nsis`, `wine64`, `wine32` (untuk installer Windows).
Artefak keluar di `dist/electron/`.

## Struktur repo

```
*.go            sumber agent (main, config, api, agent, tools, repl, web, desktop)
webui/          Web UI + PWA (di-embed ke binary lewat go:embed)
desktop/        Electron main process, ikon, build_cfgs.sh
scripts/        build-cli.sh (7 target CLI, termasuk android/arm64)
assets/         logo & banner
docs/           catatan tambahan
.github/        workflow rilis (build + SHA256SUMS)
```

## Lisensi

MIT — lihat [LICENSE](LICENSE). Ditulis dari nol dalam Go dengan shell desktop Electron.
