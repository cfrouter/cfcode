// Autostart saat login: Linux memakai file XDG ~/.config/autostart/cfcode.desktop,
// Windows/macOS memakai login item Electron (dipanggil dari main.js).
const fs = require("fs");
const path = require("path");

function desktopEntry(exec) {
  return [
    "[Desktop Entry]",
    "Type=Application",
    "Name=cfcode",
    "Comment=Coding agent untuk CFrouter",
    'Exec="' + exec + '"',
    "Terminal=false",
    "X-GNOME-Autostart-enabled=true",
    "",
  ].join("\n");
}

function autostartFile(appData) {
  return path.join(appData, "autostart", "cfcode.desktop");
}

function setLinuxAutostart(appData, exec, enabled) {
  const file = autostartFile(appData);
  if (enabled) {
    fs.mkdirSync(path.dirname(file), { recursive: true });
    fs.writeFileSync(file, desktopEntry(exec));
  } else {
    try { fs.rmSync(file, { force: true }); } catch (_) {}
  }
  return file;
}

module.exports = { desktopEntry, autostartFile, setLinuxAutostart };
