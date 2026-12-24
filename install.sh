#!/usr/bin/env sh
# cfcode CLI installer — Linux & macOS
# Pakai: curl -fsSL https://raw.githubusercontent.com/cfrouter/cfcode/main/install.sh | sh
set -eu

REPO="cfrouter/cfcode"
BIN="cfcode"
PREFIX="${CFCODE_PREFIX:-$HOME/.local/bin}"
VER="${CFCODE_VERSION:-latest}"

os="$(uname -s | tr '[:upper:]' '[:lower:]')"
arch="$(uname -m)"
case "$arch" in
  x86_64|amd64) arch="amd64" ;;
  aarch64|arm64) arch="arm64" ;;
  *) echo "arsitektur tidak didukung: $arch" >&2; exit 1 ;;
esac
case "$os" in
  linux|darwin) ;;
  *) echo "OS tidak didukung: $os" >&2; exit 1 ;;
esac
# Termux (Android): uname -s = Linux, tapi butuh binary GOOS=android (resolver DNS).
if [ "$os" = linux ] && { [ -n "${TERMUX_VERSION:-}" ] || [ "${PREFIX:-}" = "/data/data/com.termux/files/usr" ]; }; then
  os="android"
fi

asset="cfcode-${os}-${arch}"
if [ "$VER" = "latest" ]; then
  base="https://github.com/${REPO}/releases/latest/download"
else
  base="https://github.com/${REPO}/releases/download/${VER}"
fi
url="${base}/${asset}"
sums_url="${base}/SHA256SUMS"

tmpdir="$(mktemp -d)"
trap 'rm -rf "$tmpdir"' EXIT
tmp="$tmpdir/$BIN"

echo "mengunduh ${asset} ..."
curl -fsSL "$url" -o "$tmp"
curl -fsSL "$sums_url" -o "$tmpdir/SHA256SUMS" || { echo "gagal ambil SHA256SUMS" >&2; exit 1; }

# Verifikasi tanda tangan Ed25519 SHA256SUMS (bila tersedia + openssl ada).
# Kunci publik ini adalah trust anchor yang sama dengan release-pubkey.pem.
pubkey="$tmpdir/cfcode-release-pubkey.pem"
cat > "$pubkey" <<'PUBKEY'
-----BEGIN PUBLIC KEY-----
MCowBQYDK2VwAyEA8jlraC9U08YRWtQTX94eUDuCakoYiQx8U82g26EFvzI=
-----END PUBLIC KEY-----
PUBKEY
if curl -fsSL "${base}/SHA256SUMS.sig" -o "$tmpdir/SHA256SUMS.sig" 2>/dev/null; then
  if command -v openssl >/dev/null 2>&1; then
    if ! openssl pkeyutl -verify -rawin -pubin -inkey "$pubkey" -in "$tmpdir/SHA256SUMS" -sigfile "$tmpdir/SHA256SUMS.sig" >/dev/null 2>&1; then
      echo "SIGNATURE MISMATCH untuk SHA256SUMS" >&2
      exit 1
    fi
    echo "tanda tangan OK"
  else
    echo "peringatan: openssl tidak ada — tanda tangan SHA256SUMS tidak diverifikasi" >&2
  fi
else
  echo "peringatan: SHA256SUMS.sig tidak tersedia — hanya checksum yang diverifikasi" >&2
fi

expected="$(awk -v f="$asset" '$2 == f { print $1 }' "$tmpdir/SHA256SUMS" | head -1)"
if [ -z "$expected" ]; then
  echo "checksum untuk $asset tidak ada di SHA256SUMS" >&2
  exit 1
fi
if command -v sha256sum >/dev/null 2>&1; then
  actual="$(sha256sum "$tmp" | awk '{ print $1 }')"
elif command -v shasum >/dev/null 2>&1; then
  actual="$(shasum -a 256 "$tmp" | awk '{ print $1 }')"
elif command -v openssl >/dev/null 2>&1; then
  actual="$(openssl dgst -sha256 "$tmp" | awk '{ print $NF }')"
else
  echo "tidak ada sha256sum/shasum/openssl — tidak bisa memverifikasi checksum" >&2
  exit 1
fi
if [ "$actual" != "$expected" ]; then
  echo "CHECKSUM MISMATCH untuk $asset" >&2
  echo "  expected: $expected" >&2
  echo "  actual  : $actual" >&2
  exit 1
fi
echo "checksum OK"

chmod +x "$tmp"
mkdir -p "$PREFIX"
# pasang atomik: tulis ke file sementara di direktori tujuan lalu rename
install_tmp="$PREFIX/.${BIN}.new.$$"
cp "$tmp" "$install_tmp"
mv -f "$install_tmp" "$PREFIX/$BIN"
echo "terpasang: $PREFIX/$BIN"
# Binary Go statis; pada distro musl (Alpine) linker butuh kompatibilitas glibc.
if [ -f /etc/alpine-release ] && ! "$PREFIX/$BIN" --version >/dev/null 2>&1; then
  if command -v apk >/dev/null 2>&1; then
    echo "Alpine terdeteksi: install gcompat agar binary glibc bisa jalan"
    apk add --no-cache gcompat >/dev/null 2>&1 || echo "jalankan manual: apk add gcompat" >&2
  fi
fi
case ":$PATH:" in
  *":$PREFIX:"*) ;;
  *) echo "catatan: tambahkan $PREFIX ke PATH, mis.  export PATH=\"$PREFIX:\$PATH\"" ;;
esac
"$PREFIX/$BIN" --version
echo
echo "lanjut:  cfcode setup   (simpan API key CFrouter), lalu  cfcode  atau  cfcode web"
