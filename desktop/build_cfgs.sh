#!/usr/bin/env bash
set -euo pipefail
SELF="$(cd "$(dirname "$0")" && pwd)/$(basename "$0")"
DIR="$(cd "$(dirname "$0")" && pwd)"
cd "$DIR"
VER="${VER:-$(tr -d '\n' < "$DIR/../VERSION")}"
OUT="../dist/electron"
mkdir -p "$OUT"
export CSC_IDENTITY_AUTO_DISCOVERY=false
export ELECTRON_BUILDER_CACHE="$HOME/.cache/electron-builder"

write_cfg() { # $1=out file  $2=bin from  $3=dest  $4=extra json fragment
cat > "$1" <<JSON
{
  "appId": "id.cfrouter.cfcode",
  "productName": "cfcode",
  "extraMetadata": { "version": "$VER" },
  "copyright": "Copyright © 2026 CFrouter",
  "publish": [{ "provider": "github", "owner": "cfrouter", "repo": "cfcode" }],
  "directories": { "output": "$OUT", "buildResources": "build" },
  "files": ["main.js", "preload.js", "package.json", "updater-integrity.js", "window-bounds.js", "autostart.js", "build/icon.png"],
  "extraResources": [ { "from": "$2", "to": "$3" } ],
  "win": { "target": [{ "target": "nsis", "arch": ["x64"] }], "artifactName": "cfcode-setup-windows-\${arch}.\${ext}", "icon": "build/icon.png", "requestedExecutionLevel": "asInvoker" },
  "nsis": { "oneClick": false, "perMachine": false, "allowElevation": false, "allowToChangeInstallationDirectory": true, "createDesktopShortcut": true, "createStartMenuShortcut": true, "shortcutName": "cfcode", "runAfterFinish": true, "uninstallDisplayName": "cfcode", "deleteAppDataOnUninstall": false },
  "mac": { "target": ["zip"], "artifactName": "cfcode-macos-\${arch}.\${ext}", "icon": "build/icon.png", "category": "public.app-category.developer-tools", "identity": null },
  "linux": { "target": ["deb", "AppImage"], "artifactName": "cfcode-linux-\${arch}.\${ext}", "icon": "build/icon.png", "category": "Development", "synopsis": "Coding agent untuk CFrouter", "description": "cfcode — Coding agent untuk CFrouter (aplikasi desktop + CLI)", "maintainer": "CFrouter <cfrouter@users.noreply.github.com>" },
  "deb": { "depends": ["libgtk-3-0", "libnotify4", "libnss3", "libxss1", "libxtst6", "xdg-utils", "libatspi2.0-0", "libsecret-1-0"] }
}
JSON
}

case "${1:-all}" in
  linux)
    write_cfg cfg-linux.json "../dist/cfcode-linux-amd64" "cfcode/cfcode"
    npx electron-builder --linux --x64 --publish never --config cfg-linux.json
    ;;
  linux-arm64)
    write_cfg cfg-linux-arm64.json "../dist/cfcode-linux-arm64" "cfcode/cfcode"
    npx electron-builder --linux --arm64 --publish never --config cfg-linux-arm64.json
    ;;
  win)
    write_cfg cfg-win.json "../dist/cfcode-windows-amd64.exe" "cfcode/cfcode.exe"
    npx electron-builder --win nsis --x64 --publish never --config cfg-win.json
    ;;
  mac)
    write_cfg cfg-mac.json "../dist/cfcode-darwin-arm64" "cfcode/cfcode"
    npx electron-builder --mac zip --arm64 --publish never --config cfg-mac.json
    ;;
  mac-x64)
    write_cfg cfg-mac-x64.json "../dist/cfcode-darwin-amd64" "cfcode/cfcode"
    npx electron-builder --mac zip --x64 --publish never --config cfg-mac-x64.json
    ;;
  all)
    "$SELF" linux; "$SELF" win; "$SELF" mac; "$SELF" mac-x64 ;;
esac
ls -lh "$OUT" | tail -10
