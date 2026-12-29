#!/usr/bin/env sh
# Tanda tangani SHA256SUMS rilis dengan kunci Ed25519 lokal.
# Pakai: scripts/sign-release.sh <dir-berisi-SHA256SUMS> [private-key.pem]
# Default private key: ~/.cfcode-release-signing/private.pem
#
# Fail-closed dan selaras dengan CI (release.yml):
# - kunci privat WAJIB cocok dengan release-pubkey.pem / kunci yang di-embed
#   di updater (updater-integrity.js, install.sh, install.ps1);
# - hasil tanda tangan diverifikasi ulang sebelum skrip keluar sukses;
# - manifest wajib memuat SHA256SUMS itu sendiri dan semua artefak di direktori.
set -eu

DIR="${1:-dist}"
KEY="${2:-$HOME/.cfcode-release-signing/private.pem}"
SUMS="$DIR/SHA256SUMS"
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
PUBKEY="$ROOT/release-pubkey.pem"

if [ ! -f "$SUMS" ]; then
  echo "SHA256SUMS tidak ditemukan di $DIR" >&2
  exit 1
fi
if [ ! -f "$KEY" ]; then
  echo "kunci privat tidak ditemukan: $KEY" >&2
  exit 1
fi
if [ ! -f "$PUBKEY" ]; then
  echo "release-pubkey.pem tidak ditemukan di root repo: $PUBKEY" >&2
  exit 1
fi
if ! command -v openssl >/dev/null 2>&1; then
  echo "openssl tidak ada — tidak bisa menandatangani" >&2
  exit 1
fi

# Kunci privat harus benar-benar pasangan dari kunci publik rilis.
openssl pkey -in "$KEY" -pubout -out /tmp/sign-release-pub.$$.pem 2>/dev/null
if ! cmp -s /tmp/sign-release-pub.$$.pem "$PUBKEY"; then
  rm -f /tmp/sign-release-pub.$$.pem
  echo "kunci privat TIDAK cocok dengan release-pubkey.pem — manifest akan ditolak updater" >&2
  exit 1
fi
rm -f /tmp/sign-release-pub.$$.pem

openssl pkeyutl -sign -rawin -inkey "$KEY" -in "$SUMS" -out "$SUMS.sig"

# Verifikasi ulang hasilnya dengan kunci publik rilis.
if ! openssl pkeyutl -verify -rawin -pubin -inkey "$PUBKEY" -in "$SUMS" -sigfile "$SUMS.sig" >/dev/null 2>&1; then
  echo "verifikasi tanda tangan GAGAL — $SUMS.sig dihapus" >&2
  rm -f "$SUMS.sig"
  exit 1
fi

# Manifest harus meng-cover semua artefak di direktori (tanpa file yatim).
missing=0
for f in "$DIR"/*; do
  base="$(basename "$f")"
  [ "$base" = "SHA256SUMS" ] && continue
  [ "$base" = "SHA256SUMS.sig" ] && continue
  if ! grep -q "  $base\$" "$SUMS"; then
    echo "PERINGATAN: $base tidak ada di SHA256SUMS" >&2
    missing=1
  fi
done
if [ "$missing" = "1" ]; then
  echo "manifest tidak lengkap — regenerasi SHA256SUMS (sha256sum *) lalu tanda tangani ulang" >&2
  exit 1
fi

echo "tanda tangan dibuat dan terverifikasi: $SUMS.sig"
