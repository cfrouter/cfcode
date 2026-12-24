# Konfigurasi

File: `~/.cfcode/config.json` (Windows: `%USERPROFILE%\.cfcode\config.json`), mode 0600, ditulis atomik.

```json
{
  "base_url": "https://api.cfrouter.com/v1",
  "api_key": "sk-...",
  "model": "agnes-3.0-flash",
  "auto_approve": false,
  "max_turns": 200,
  "full_access": false,
  "context_limit": 100000
}
```

Urutan prioritas runtime: flag CLI → env → file → default.

Env:
- `CFROUTER_API_KEY`
- `CFROUTER_BASE_URL` (default `https://api.cfrouter.com/v1`, alternatif `https://api.cfrouter.my.id/v1`)
- `CFCODE_MODEL`
- `CFCODE_AUTO_APPROVE=1`
- `CFCODE_WEB_TOKEN` (token sesi Web UI; default acak per proses)
- `CFCODE_ALLOW_REMOTE=1` (izinkan bind non-loopback — tidak disarankan)
- `CFCODE_FULL_ACCESS=1` (akses penuh ke seluruh komputer)
- `CFCODE_ONCE_NONCE` (internal: nonce sekali pakai untuk mode desktop)
- `CFCODE_DESKTOP=1` (internal: mode jendela desktop — URL bertoken tidak dicetak)
- `CFCODE_CONNECTORS_DISABLED=1` (internal: proses desktop tanpa kepemilikan bridge Telegram/Discord; satu jendela ditunjuk sebagai pemilik connector)
- `CFCODE_WORKSPACE` (Electron desktop: folder kerja awal bila `workspace.json` belum ada)
- `CFCODE_MAC_UPDATER=1` (Electron macOS: aktifkan auto-update setelah build ditandatangani)
- `NO_COLOR=1` (matikan warna di CLI)
- Connectors: `~/.cfcode/connectors.json` (0600) — token Telegram/Discord + allowlist, daftar server MCP (name/command/args/enabled). Diedit lewat halaman **Connectors** atau file.
- `CFCODE_USAGE_URL` (override endpoint pemakaian; default `https://cfrouter.com/usage/api/all` untuk key produksi; wajib https, http hanya untuk loopback)

Catatan: `max_turns` (default 200, rentang 1..1000) dan `context_limit` bisa diubah lewat Web UI (Pengaturan), CLI `config set`, atau file `config.json`.

Diagnosa: `cfcode doctor` memeriksa config (ada/rusak/izin 600), base URL, API key, model, workspace, sesi korup, automations, plugin, backend, dan mode akses; `cfcode doctor --json` untuk scripting (exit 1 bila ada status `gagal`).

Profil & pemakaian: Web UI memanggil `GET /api/usage` (butuh token sesi) yang meneruskan ke portal produksi `https://cfrouter.com/usage/api/all` dengan header `X-Api-Key` dari key di config. Hanya key produksi `*.cfrouter.com` yang didukung; key lain mengembalikan `available:false`. Cache 60 detik (`?fresh=1` memaksa ambil ulang).

Mengubah:
```sh
cfcode setup                       # interaktif
cfcode config set model=agnes-3.0-flash
cfcode config set base_url=https://api.cfrouter.my.id/v1
cfcode config set context_limit=100000   # perkiraan batas token sebelum auto-compaction
cfcode config set max_turns=500           # batas langkah per pesan (1..1000, default 200)
cfcode config set auto_approve=true       # auto-approve semua tool (hati-hati)
cfcode config set full_access=true         # akses penuh ke luar workspace
cfcode config                       # lihat (key disamarkan)
```

## Android / Termux

Saat cfcode berjalan di Android (Termux), `androidSetup()` di `android.go` otomatis:
- memasang resolver DNS lewat `/dev/socket/dnsproxyd` (perintah `resnsend`, sama seperti bionic), dengan fallback ke nameserver di `$PREFIX/etc/resolv.conf`;
- memilih CA root `$PREFIX/etc/tls/cert.pem` → `SSL_CERT_FILE`, atau `/system/etc/security/cacerts` → `SSL_CERT_DIR`;
- memakai `TMPDIR=$PREFIX/tmp` bila `TMPDIR` kosong.

`run_command` dan skrip plugin memakai `bash` bila ada di PATH, fallback ke `sh`.
Tidak ada env tambahan yang wajib diatur user; override `SSL_CERT_FILE`/`SSL_CERT_DIR` tetap dihormati.

`context_limit` (default 100000): saat perkiraan token percakapan (pesan + system prompt +
skema tool) mencapai 80% batas, pesan lama otomatis diringkas menjadi satu ringkasan dan N
pesan terakhir dipertahankan. Di Web UI batas ini tampil di meter konteks (dock di bawah
kotak input) dan di event `context`.
