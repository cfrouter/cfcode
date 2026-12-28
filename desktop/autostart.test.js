// Uji node --test: file autostart XDG Linux dibuat/dihapus dengan benar.
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("fs");
const os = require("os");
const path = require("path");
const { desktopEntry, autostartFile, setLinuxAutostart } = require("./autostart");

test("desktopEntry memuat Exec ter-quote dan tipe Application", () => {
  const e = desktopEntry("/opt/cfcode/cfcode");
  assert.match(e, /^\[Desktop Entry\]/);
  assert.match(e, /Type=Application/);
  assert.match(e, /Exec="\/opt\/cfcode\/cfcode"/);
  assert.match(e, /X-GNOME-Autostart-enabled=true/);
});

test("setLinuxAutostart membuat lalu menghapus file .desktop", () => {
  const appData = fs.mkdtempSync(path.join(os.tmpdir(), "cfcode-autostart-"));
  const file = setLinuxAutostart(appData, "/usr/bin/cfcode", true);
  assert.equal(file, autostartFile(appData));
  assert.ok(fs.existsSync(file));
  assert.match(fs.readFileSync(file, "utf8"), /Exec="\/usr\/bin\/cfcode"/);
  setLinuxAutostart(appData, "/usr/bin/cfcode", false);
  assert.equal(fs.existsSync(file), false);
  // mematikan saat file belum ada tidak boleh melempar
  setLinuxAutostart(appData, "/usr/bin/cfcode", false);
});

test("setLinuxAutostart menimpa Exec saat path berubah (AppImage)", () => {
  const appData = fs.mkdtempSync(path.join(os.tmpdir(), "cfcode-autostart-"));
  setLinuxAutostart(appData, "/home/a/Downloads/cfcode-0.4.0.AppImage", true);
  const file = setLinuxAutostart(appData, "/home/a/Downloads/cfcode-0.5.0.AppImage", true);
  const isi = fs.readFileSync(file, "utf8");
  assert.match(isi, /cfcode-0\.5\.0\.AppImage/);
  assert.doesNotMatch(isi, /0\.4\.0/);
});
