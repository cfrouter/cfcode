#!/usr/bin/env sh
# Tanda tangani SHA256SUMS rilis dengan kunci Ed25519 lokal.
# Pakai: scripts/sign-release.sh <dir-berisi-SHA256SUMS> [private-key.pem]
# Default private key: ~/.cfcode-release-signing/private.pem
set -eu

DIR="${1:-dist}"
KEY="${2:-$HOME/.cfcode-release-signing/private.pem}"
SUMS="$DIR/SHA256SUMS"

if [ ! -f "$SUMS" ]; then
  echo "SHA256SUMS tidak ditemukan di $DIR" >&2
  exit 1
fi
if [ ! -f "$KEY" ]; then
  echo "kunci privat tidak ditemukan: $KEY" >&2
  exit 1
fi
if ! command -v openssl >/dev/null 2>&1; then
  echo "openssl tidak ada — tidak bisa menandatangani" >&2
  exit 1
fi

openssl pkeyutl -sign -rawin -inkey "$KEY" -in "$SUMS" -out "$SUMS.sig"
echo "tanda tangan dibuat: $SUMS.sig"
echo "verifikasi dengan kunci publik release-pubkey.pem:"
echo "  openssl pkeyutl -verify -rawin -pubin -inkey release-pubkey.pem -in $SUMS -sigfile $SUMS.sig"
