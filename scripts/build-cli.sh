#!/usr/bin/env bash
# Build binary CLI cfcode untuk 6 target (dipakai install.sh / install.ps1).
# Artefak desktop (Electron) dibangun terpisah: desktop/build_cfgs.sh
set -euo pipefail
export PATH="$PATH:/usr/local/go/bin"

VER="${VER:-$(tr -d '\n' < "$(dirname "$0")/../VERSION")}"
cd "$(dirname "$0")/.."
ROOT="$(pwd)"
LDFLAGS="-s -w -X main.Version=$VER"

echo "== build CLI 7 target (v$VER) =="
for t in linux/amd64 linux/arm64 android/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64; do
  os=${t%/*}; arch=${t#*/}; ext=""; [ "$os" = windows ] && ext=".exe"
  GOOS=$os GOARCH=$arch CGO_ENABLED=0 go build -trimpath -ldflags "$LDFLAGS" -o "dist/cfcode-$os-$arch$ext" .
done
ls -lh dist/cfcode-*
