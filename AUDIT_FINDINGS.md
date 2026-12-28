# cfcode audit findings — 2026-12-28

## Perubahan dalam working tree (belum dirilis)
- Akses baca file/folder luar workspace memakai grant path-terikat, sekali pakai, TTL 60 detik, bukan `confirm=1`.
- `write_file` / `edit_file` mencatat snapshot in-memory dan hash hasil. UI menyediakan Undo; endpoint menolak undo setelah file berubah lagi.
- Test grant untuk file luar, replay, dan mismatch path.
- Verifikasi lokal: go test, race, vet, staticcheck, JS syntax, build semua 7 CLI target, serta Linux `.deb`/AppImage + smoke test; 8 E2E/unit JS test lulus.
- `npm ci` awal gagal karena lockfile menunjuk chromium-pickle-js 0.2.1 yang tidak terbit. Pin dependency valid 0.2.0; audit npm bersih (0 advisories).

## Risiko / catatan audit
- Grant dibuat oleh endpoint authenticated yang sama setelah konfirmasi JS native `confirm()`. Ini mencegah query `confirm=1` bypass dan mereplay grant, tetapi tidak membuat browser session XSS-proof; token/cookie tetap menjadi batas keamanan utama.
- Snapshot undo in-memory hilang saat proses restart dan dibatasi 8 MiB untuk file awal. Ini perlu didokumentasikan pada UI; tidak menjanjikan undo lintas restart.
- Untuk `edit_file`, tool dapat mengganti lebih dari satu kemunculan jika `replace_all=true`; snapshot mengembalikan file utuh, jadi undo tetap tepat.
- Belum ada E2E browser atas tombol Undo dan grant flow setelah perubahan terakhir.
- Belum commit/push/release.
