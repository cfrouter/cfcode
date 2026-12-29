# Kebijakan Keamanan

## Lapor
Buka issue privat / GitHub Security Advisory di repo ini (jangan taruh detail exploit di issue publik).

## Model ancaman

cfcode adalah aplikasi lokal single-user:

- **Web UI/API hanya loopback** (`127.0.0.1`), dilindungi token sesi acak per proses. Request lintas situs (`Origin`/`Sec-Fetch-Site` asing) ditolak; `Content-Type` wajib JSON; ada CSP + `X-Frame-Options: DENY`.
- **Sandbox workspace**: tool file hanya bisa mengakses direktori kerja tempat cfcode dijalankan. Path `~`, absolut di luar workspace, dan symlink keluar ditolak. Di build Linux, operasi file dalam workspace memakai rantai `openat` + `O_NOFOLLOW` (buka file/ direktori dari fd root, `renameat` untuk tulis) sehingga penukaran symlink di antara validasi dan operasi (TOCTOU) tidak membawa akses keluar workspace. Build non-Linux memakai resolusi path + penolakan symlink tanpa `openat` (perlindungan TOCTOU penuh hanya di Linux).
- **Mode Akses penuh** (`--full`, `full_access`, `CFCODE_FULL_ACCESS=1`): mengizinkan path di luar workspace; tool baca di luar workspace tetap minta izin, tool tulis/command selalu minta izin kecuali auto-approve.
- **Backend eksternal** (Pi, opsional bila terpasang): berjalan dengan kebijakan CLI-nya sendiri dan bypass sandbox/approval cfcode; transkrip disimpan oleh CLI tersebut tanpa redaksi cfcode. Tanggung jawab user.
- **Persetujuan tool**: `write_file`, `edit_file`, `run_command`, `fetch_url` selalu minta izin (CLI `y/n/always`, kartu approval di Web UI). `-y` / `auto_approve` adalah opt-in yang mematikan konfirmasi — hanya untuk workspace yang dipercaya.
- **Jaringan**: `fetch_url` menolak alamat loopback/privat/link-local/metadata; `run_command` dapat menjalankan apa pun yang diizinkan user (sengaja, karena ini agent coding).
- **Rahasia**: API key disimpan di `~/.cfcode/config.json` (0600, tulis atomik). Pola API key diredaksi di pesan error & file sesi. Env var tidak pernah ditulis permanen oleh UI.
- **Pemakaian/kuota**: `GET /api/usage` hanya meneruskan API key ke endpoint portal resmi `https://cfrouter.com/usage/api/all` (default; `CFCODE_USAGE_URL` wajib https, http hanya loopback). Redirect ditolak dan header `X-Api-Key` tidak pernah diikuti ke host lain; key tidak dicatat ke log; cache di memori per hash key.
- **Desktop Windows**: installer per-user tanpa elevasi (agar SmartScreen menampilkan **Run anyway**); aplikasi memakai manifest `highestAvailable` — jika user adalah admin, UAC muncul saat launch dan semua proses anak (`cfcode web`, `run_command`, plugin) mewarisi hak administrator. Ini memperbesar dampak prompt injection yang lolos approval; jangan aktifkan auto-approve untuk konten tak terpercaya. Linux/macOS berjalan sebagai user biasa.
- **Connectors**: token Telegram/Discord disimpan di `~/.cfcode/connectors.json` (0600), hanya dikirim ke api.telegram.org / discord.com. Bridge hanya melayani chat/channel/user di allowlist (default menolak semua) dan selalu menolak tool mutating tanpa persetujuan di cfcode. Server MCP dijalankan lokal dari command yang kamu isi; tool MCP selalu butuh approval.

## Integritas rilis

- Setiap rilis harus menyertakan `SHA256SUMS` yang ditandatangani Ed25519 → `SHA256SUMS.sig`; workflow gagal bila `RELEASE_SIGNING_KEY` tidak tersedia.
- Kunci publik: [`release-pubkey.pem`](release-pubkey.pem) (trust anchor yang sama di-embed di `install.sh`, `install.ps1`, dan updater manual Electron).
- Verifikasi manual:
  ```sh
  openssl pkeyutl -verify -rawin -pubin -inkey release-pubkey.pem \
    -in SHA256SUMS -sigfile SHA256SUMS.sig
  ```
- Updater manual Electron menolak rilis bila `SHA256SUMS`, `SHA256SUMS.sig`, atau checksum aset yang dipilih hilang, dan hanya memakai checksum setelah verifikasi signature. Installer CLI selalu mencocokkan SHA-256; verifikasi signature dilakukan bila file tersedia dan `openssl` terpasang. Batas kepercayaan: kunci publik di-embed di script installer / aplikasi yang diunduh dari repo — kompromi total repo + script tetap bisa memalsukan keduanya; tanda tangan mencegah penggantian aset rilis saja.

## Batasan yang diketahui

- Binary/installer belum di-code-sign (Windows SmartScreen / macOS Gatekeeper akan memperingatkan).
- Tidak ada isolasi OS-level (container/sandbox) untuk `run_command`; batasnya adalah izin user + workspace.
- Model yang mengeksekusi prompt injection dari isi file/web tetap bisa membuat tool call; karena itu tool mutating selalu butuh izin user (jangan pakai `auto_approve` untuk repo/konten tak terpercaya).
