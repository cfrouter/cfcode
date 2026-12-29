# Plugin cfcode

cfcode **tidak punya plugin bawaan** — daftar plugin kosong sampai kamu membuatnya sendiri (lewat `Tambah plugin` → `Buat plugin Anda` atau folder manual).

Plugin = folder di `~/.cfcode/plugins/<nama>/` berisi `plugin.json` (dan file pendukung). Dibaca saat runtime, tanpa rebuild. Di Web UI/desktop: halaman **Plugin** di sidebar (tombol aktif/nonaktif, `Tambah plugin` → `Jelajahi plugin lain` / `Buat plugin Anda`); daftar plugin juga tampil di **Pengaturan → Plugin**.

## Struktur

```json
{
  "name": "review",
  "version": "1.0.0",
  "description": "Review kode cepat sebelum commit",
  "author": "CFrouter",
  "enabled": true,
  "commands": [
    { "name": "review", "description": "Review perubahan git terakhir", "prompt": "Review perubahan terakhir..." }
  ],
  "skills": [
    { "name": "review-gaya", "description": "Gaya laporan review", "file": "review-style.md" }
  ],
  "tools": [
    { "name": "lint", "description": "Jalankan linter cepat", "script": "lint.sh" }
  ]
}
```

| Bagian | Efek |
| --- | --- |
| `commands` | Perintah slash baru di chat, mis. `/review` → prompt plugin dikirim ke agent. Argumen setelah perintah ditambahkan sebagai "Tambahan dari user". |
| `skills` | File markdown yang disuntikkan ke system prompt (instruksi/gaya kerja) selama plugin aktif. |
| `tools` | Skrip yang diekspos ke model sebagai tool `plugin_<plugin>_<tool>`; skrip menerima input lewat stdin dan berjalan di direktori kerja workspace. Linux/macOS: `.py` → python3, `.js` → node, lainnya → bash. Windows: `.ps1` → powershell, `.py` → python, `.js` → node, lainnya → `cmd /C`. Tool plugin selalu minta izin. |

## Membuat plugin cepat dari aplikasi

Di halaman **Plugin**, klik `Tambah plugin` → isi nama (opsional) → `Buat plugin Anda`. Aplikasi membuat folder `~/.cfcode/plugins/<nama>/` (default `my-plugin`) yang langsung berisi:

- `plugin.json` — contoh lengkap: 1 command (`/halo`), 1 skill (`gaya.md`), 1 tool (`echo.py`)
- `gaya.md` — skill contoh yang disuntikkan ke system prompt
- `echo.py` — tool contoh (dipanggil model sebagai `plugin_<nama>_echo`, input lewat stdin)
- `README.md` — cara menambah command/skill/tool

Semua file bisa langsung diedit; perubahan dimuat otomatis. Menu `Jelajahi plugin lain` membuka dokumentasi ini di GitHub.

## Membuat plugin manual

```sh
mkdir -p ~/.cfcode/plugins/lint
cat > ~/.cfcode/plugins/lint/plugin.json <<'JSON'
{
  "name": "lint",
  "version": "1.0.0",
  "description": "Cek cepat sebelum commit",
  "commands": [
    { "name": "lint", "description": "Lint workspace", "prompt": "Jalankan pemeriksaan statis pada file yang berubah dan laporkan error dengan fix-nya." }
  ]
}
JSON
```

Perubahan folder plugin dimuat otomatis (halaman Plugin menyegarkan saat dibuka/di-klik Muat ulang).

## Keamanan

- Plugin hanya dibaca dari folder milik user; skrip plugin berjalan sebagai user cfcode dan hanya dipanggil lewat approval tool.
- Jangan memasang plugin dari sumber yang tidak dipercaya.
