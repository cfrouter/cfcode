
// Auto-update (electron-updater) untuk Windows NSIS dan Linux AppImage; paket
// lain (.deb, macOS unsigned) memakai jalur manual: cek rilis GitHub → unduh
// installer di dalam app (dengan progress) → buka file installer.
function updaterSupported() {
  if (!app.isPackaged) return false;
  if (process.platform === "linux") return !!process.env.APPIMAGE;
  if (process.platform === "darwin") return process.env.CFCODE_MAC_UPDATER === "1";
  return true;
}

let updateCheckPromise = null;
let updateWired = false;
let updateInterval = null;
let updateState = { status: "idle", version: "", percent: 0, message: "", fileName: "", path: "" };

function broadcastUpdate() {
  for (const s of sessions) {
    if (s.win && !s.win.isDestroyed()) {
      try { s.win.webContents.send("cfcode:update-status", updateState); } catch (_) {}
    }
  }
}
function setUpdateState(patch) {
  updateState = { ...updateState, ...patch };
  broadcastUpdate();
}

function compareSemver(a, b) {
  const pa = String(a).replace(/^v/, "").split(".").map((n) => parseInt(n, 10) || 0);
  const pb = String(b).replace(/^v/, "").split(".").map((n) => parseInt(n, 10) || 0);
  for (let i = 0; i < 3; i++) {
    if ((pa[i] || 0) !== (pb[i] || 0)) return (pa[i] || 0) > (pb[i] || 0) ? 1 : -1;
  }
  return 0;
}

function manualAssetName() {
  if (process.platform === "darwin") return process.arch === "arm64" ? "cfcode-macos-arm64.zip" : "cfcode-macos-x64.zip";
  if (process.platform === "linux") return process.arch === "x64" ? "cfcode-linux-amd64.deb" : "cfcode-linux-arm64.deb";
  return "cfcode-setup-windows-x64.exe";
}

// releaseBase / downloadTarget / existingVerifiedDownload: satu sumber untuk
// URL rilis dan lokasi file unduhan supaya check ulang bisa memakai installer
// yang sudah terunduh & terverifikasi (tidak mengunduh ulang 100 MB).
function releaseBase(version) {
  return `https://github.com/cfrouter/cfcode/releases/download/v${version}`;
}

function downloadTarget(version, fileName) {
  return path.join(app.getPath("downloads"), "cfcode-updates", `cfcode-${version}-${fileName}`);
}

async function existingVerifiedDownload(version, fileName) {
  const target = downloadTarget(version, fileName);
  try {
    if (!fs.statSync(target).isFile()) return "";
  } catch (_) {
    return "";
  }
  const sums = await fetchText(`${releaseBase(version)}/SHA256SUMS`);
  const signature = await fetchBuffer(`${releaseBase(version)}/SHA256SUMS.sig`);
  const expected = verifySignedChecksumManifest(sums, signature, fileName);
  const actual = await sha256File(target);
  return actual === expected ? target : "";
}

// checkManualRelease: satu pemeriksaan dalam satu waktu (start, timer 4 jam,
// menu, dan IPC bisa memanggil bersamaan) supaya status unduhan tidak tertimpa.
let manualCheckPromise = null;
function checkManualRelease() {
  if (manualCheckPromise) return manualCheckPromise;
  manualCheckPromise = runManualCheck().finally(() => { manualCheckPromise = null; });
  return manualCheckPromise;
}

async function runManualCheck() {
  if (updateState.status === "downloading") return updateState;
  setUpdateState({ status: "checking", message: "" });
  try {
    const res = await fetch("https://api.github.com/repos/cfrouter/cfcode/releases/latest", {
      headers: { "User-Agent": "cfcode/" + app.getVersion(), Accept: "application/vnd.github+json" },
      signal: AbortSignal.timeout(15000),
    });
    if (!res.ok) throw new Error("HTTP " + res.status);
    const data = await res.json();
    const latest = String(data.tag_name || "").replace(/^v/, "");
    if (!latest) throw new Error("tag rilis tidak terbaca");
    if (compareSemver(latest, app.getVersion()) <= 0) {
      setUpdateState({ status: "up-to-date", version: app.getVersion(), percent: 0 });
      return;
    }
    const name = manualAssetName();
    const url = `${releaseBase(latest)}/${name}`;
    let existing = "";
    try { existing = await existingVerifiedDownload(latest, name); } catch (_) { existing = ""; }
    if (existing) {
      setUpdateState({
        status: "manual-downloaded",
        version: latest,
        percent: 100,
        fileName: name,
        path: existing,
        message: "",
        url,
      });
      return;
    }
    setUpdateState({
      status: "manual-available",
      version: latest,
      percent: 0,
      fileName: name,
      path: "",
      message: "",
      url,
    });
  } catch (e) {
    setUpdateState({ status: "error", message: "Gagal memeriksa pembaruan: " + (e && e.message) });
  }
}

async function fetchText(url) {
  return new Promise((resolve, reject) => {
    const go = (u, redirects = 0) => {
      const req = https.get(u, { headers: { "User-Agent": "cfcode/" + app.getVersion() } }, (res) => {
        if (res.statusCode >= 300 && res.statusCode < 400 && res.headers.location && redirects < 5) {
          res.resume();
          go(new URL(res.headers.location, u).toString(), redirects + 1);
          return;
        }
        if (res.statusCode !== 200) {
          res.resume();
          reject(new Error("HTTP " + res.statusCode));
          return;
        }
        let body = "";
        res.setEncoding("utf8");
        res.on("data", (d) => { if (body.length < 256 * 1024) body += d; });
        res.on("end", () => resolve(body));
        res.on("error", reject);
      });
      req.on("error", reject);
      req.setTimeout(30000, () => req.destroy(new Error("timeout")));
    };
    go(url);
  });
}

function fetchBuffer(url) {
  return new Promise((resolve, reject) => {
    const go = (u, redirects = 0) => {
      const req = https.get(u, { headers: { "User-Agent": "cfcode/" + app.getVersion() } }, (res) => {
        if (res.statusCode >= 300 && res.statusCode < 400 && res.headers.location && redirects < 5) {
          res.resume();
          go(new URL(res.headers.location, u).toString(), redirects + 1);
          return;
        }
        if (res.statusCode !== 200) {
          res.resume();
          reject(new Error("HTTP " + res.statusCode));
          return;
        }
        const chunks = [];
        let size = 0;
        res.on("data", (chunk) => {
          size += chunk.length;
          if (size > 1024 * 1024) {
            res.destroy(new Error("SHA256SUMS.sig terlalu besar"));
            return;
          }
          chunks.push(chunk);
        });
        res.on("end", () => resolve(Buffer.concat(chunks)));
        res.on("error", reject);
      });
      req.on("error", reject);
      req.setTimeout(30000, () => req.destroy(new Error("timeout")));
    };
    go(url);
  });
}

function sha256File(file) {
  return new Promise((resolve, reject) => {
    const h = crypto.createHash("sha256");
    const st = fs.createReadStream(file);
    st.on("error", reject);
    h.on("error", reject);
    st.on("data", (d) => h.update(d));
    st.on("end", () => resolve(h.digest("hex")));
  });
}

const { verifySignedChecksumManifest, channelFileName, verifySignedManifestHash } = require("./updater-integrity");

// electron-updater hanya membandingkan sha512 dari latest*.yml yang TIDAK
// ditandatangani (diambil dari repo rilis yang sama). Sebelum mengunduh lewat
// autoUpdater, pastikan file kanal itu sendiri masuk SHA256SUMS bertanda tangan
// Ed25519 — kalau tidak, rilis bisa ditukar dengan manifest palsu.
async function verifyLatestChannelSigned(version) {
  const file = channelFileName(process.platform, process.arch);
  const sums = await fetchText(`${releaseBase(version)}/SHA256SUMS`);
  const signature = await fetchBuffer(`${releaseBase(version)}/SHA256SUMS.sig`);
  const yml = await fetchText(`${releaseBase(version)}/${file}`);
  verifySignedManifestHash(sums, signature, file, Buffer.from(yml, "utf8"));
  return true;
}

async function downloadManualUpdate() {
  const url = updateState.url;
  if (!url) {
    setUpdateState({ status: "error", message: "URL pembaruan tidak tersedia" });
    return;
  }
  const dir = path.join(app.getPath("downloads"), "cfcode-updates");
  try { fs.mkdirSync(dir, { recursive: true }); } catch (_) {}
  const target = downloadTarget(updateState.version, updateState.fileName);
  const part = target + ".part";
  setUpdateState({ status: "downloading", percent: 0, message: "" });
  try {
    // Signature Ed25519 wajib diverifikasi sebelum checksum dipakai sebagai trust.
    const base = releaseBase(updateState.version);
    const sums = await fetchText(`${base}/SHA256SUMS`);
    const signature = await fetchBuffer(`${base}/SHA256SUMS.sig`);
    const expected = verifySignedChecksumManifest(sums, signature, updateState.fileName);

    await new Promise((resolve, reject) => {
      const go = (u, redirects = 0) => {
        const req = https.get(u, { headers: { "User-Agent": "cfcode/" + app.getVersion() } }, (res) => {
          if (res.statusCode >= 300 && res.statusCode < 400 && res.headers.location && redirects < 5) {
            res.resume();
            go(new URL(res.headers.location, u).toString(), redirects + 1);
            return;
          }
          if (res.statusCode !== 200) {
            res.resume();
            reject(new Error("HTTP " + res.statusCode));
            return;
          }
          const total = parseInt(res.headers["content-length"] || "0", 10);
          const out = fs.createWriteStream(part);
          let got = 0;
          let lastPercent = -1;
          res.on("data", (d) => {
            got += d.length;
            if (total > 0) {
              const pct = Math.min(100, Math.round((got / total) * 100));
              if (pct !== lastPercent) {
                lastPercent = pct;
                setUpdateState({ percent: pct });
              }
            }
          });
          pipeline(res, out)
            .then(() => {
              if (!res.complete || (total > 0 && got !== total)) {
                reject(new Error("unduhan terputus (diterima " + got + " dari " + total + " byte)"));
                return;
              }
              resolve();
            })
            .catch((e) => reject(e));
        });
        req.on("error", reject);
        req.setTimeout(60000, () => req.destroy(new Error("timeout")));
      };
      go(url);
    });
    const actual = await sha256File(part);
    if (actual !== expected) {
      throw new Error("checksum SHA256 tidak cocok (unduhan tidak utuh)");
    }
    fs.renameSync(part, target);
    setUpdateState({ status: "manual-downloaded", percent: 100, path: target, message: "" });
  } catch (e) {
    try { fs.rmSync(part, { force: true }); } catch (_) {}
    setUpdateState({ status: "error", percent: 0, message: "Gagal mengunduh pembaruan: " + (e && e.message) });
  }
}

function wireUpdater() {
  if (updateWired) return;
  updateWired = true;
  autoUpdater.autoDownload = false;
  autoUpdater.autoInstallOnAppQuit = true;
  autoUpdater.on("error", (err) => {
    log("updater error: " + (err && err.message));
    setUpdateState({ status: "error", message: (err && err.message) || "kesalahan updater" });
  });
  autoUpdater.on("checking-for-update", () => setUpdateState({ status: "checking", message: "" }));
  autoUpdater.on("update-not-available", () => setUpdateState({ status: "up-to-date", version: app.getVersion() }));
  autoUpdater.on("update-available", (info) => {
    log("update available " + info.version);
    setUpdateState({ status: "available", version: info.version, percent: 0, message: "" });
  });
  autoUpdater.on("download-progress", (p) => setUpdateState({ status: "downloading", percent: Math.round(p.percent || 0) }));
  autoUpdater.on("update-downloaded", (info) => {
    log("update downloaded " + info.version);
    setUpdateState({ status: "downloaded", version: info.version, percent: 100, message: "" });
  });
}

// checkForUpdatesNow: hasil tersimpan di updateState dan di-broadcast ke Web UI
// (banner update di sidebar). Manual check memakai dialog hanya untuk "terbaru"/error.
async function checkForUpdatesNow() {
  if (!updaterSupported()) {
    await checkManualRelease();
    return updateState;
  }
  wireUpdater();
  if (updateCheckPromise) return updateCheckPromise;
  setUpdateState({ status: "checking", message: "" });
  updateCheckPromise = autoUpdater
    .checkForUpdates()
    .catch((e) => {
      log("check update gagal: " + (e && e.message));
      setUpdateState({ status: "error", message: (e && e.message) || "gagal memeriksa pembaruan" });
    })
    .finally(() => {
      updateCheckPromise = null;
    });
  await updateCheckPromise;
  return updateState;
}

async function downloadUpdateNow() {
  if (updateState.status === "available") {
    // Manifest kanal wajib lolos verifikasi tanda tangan SEBELUM unduh.
    try {
      await verifyLatestChannelSigned(updateState.version);
    } catch (e) {
      log("verifikasi manifest update gagal: " + (e && e.message));
      setUpdateState({ status: "error", message: "Manifest pembaruan tidak lolos verifikasi: " + (e && e.message) });
      return updateState;
    }
    setUpdateState({ status: "downloading", percent: 0 });
    try {
      await autoUpdater.downloadUpdate();
    } catch (e) {
      setUpdateState({ status: "error", message: "Gagal mengunduh pembaruan: " + (e && e.message) });
    }
    return updateState;
  }
  if (updateState.status === "manual-available") {
    await downloadManualUpdate();
    return updateState;
  }
  return updateState;
}

async function confirmInstall(title, detail) {
  try {
    const r = await dialog.showMessageBox(dialogParent(), {
      type: "question",
      title: "cfcode",
      message: title,
      detail,
      buttons: ["Pasang sekarang", "Nanti"],
      defaultId: 1,
      cancelId: 1,
    });
    return r.response === 0;
  } catch (_) {
    return false;
  }
}

async function installUpdateNow() {
  if (updateState.status === "downloaded") {
    const ok = await confirmInstall("Pembaruan siap dipasang", "cfcode akan ditutup dan diperbarui sekarang. Turn yang sedang berjalan akan terhenti.");
    if (!ok) return false;
    // app.isQuitting di-set oleh handler before-quit; jangan dikunci di sini
    // supaya kegagalan quitAndInstall tidak mematikan close-to-tray permanen.
    autoUpdater.quitAndInstall();
    return true;
  }
  if (updateState.status === "manual-downloaded" && updateState.path) {
    if (!fs.existsSync(updateState.path)) {
      setUpdateState({ status: "manual-available", path: "", percent: 0, message: "File installer tidak ditemukan — unduh ulang." });
      return false;
    }
    const ok = await confirmInstall("Pasang pembaruan " + (updateState.version || ""), "Installer akan dibuka sekarang. Turn yang sedang berjalan tetap berjalan sampai aplikasi dipasang ulang.");
    if (!ok) return false;
    // Verifikasi ulang tepat sebelum dipasang: file di folder unduhan bisa
    // diganti setelah pemeriksaan awal (TOCTOU), dan .deb dijalankan sebagai root.
    try {
      const base = releaseBase(updateState.version);
      const sums = await fetchText(`${base}/SHA256SUMS`);
      const signature = await fetchBuffer(`${base}/SHA256SUMS.sig`);
      const expected = verifySignedChecksumManifest(sums, signature, updateState.fileName);
      const actual = await sha256File(updateState.path);
      if (actual !== expected) throw new Error("checksum SHA256 tidak cocok");
    } catch (e) {
      setUpdateState({ status: "manual-available", path: "", percent: 0, message: "Installer tidak lolos verifikasi — unduh ulang: " + (e && e.message) });
      return false;
    }
    // .deb: tampilkan perintah dpkg (xdg-open bisa membuka archive manager).
    if (process.platform === "linux" && /\.deb$/i.test(updateState.path)) {
      const cmd = 'sudo dpkg -i "' + updateState.path + '"';
      try {
        const r = await dialog.showMessageBox(dialogParent(), {
          type: "info",
          title: "cfcode",
          message: "Pasang paket .deb lewat terminal",
          detail: cmd,
          buttons: ["Salin perintah", "Buka folder", "Tutup"],
          defaultId: 0,
          cancelId: 2,
        });
        if (r.response === 0) { clipboard.writeText(cmd); return true; }
        if (r.response === 1) { shell.showItemInFolder(updateState.path); return true; }
        return false;
      } catch (_) {}
    }
    // shell.openPath mengembalikan string error ("" = sukses).
    const err = await shell.openPath(updateState.path);
    if (err) {
      log("gagal membuka installer: " + err);
      setUpdateState({ status: "manual-downloaded", message: "Gagal membuka installer: " + err });
      return false;
    }
    return true;
  }
  return false;
}

// setupUpdater: cek saat start + tiap 4 jam.
function setupUpdater() {
  if (updateInterval) return;
  checkForUpdatesNow().catch(() => {});
  updateInterval = setInterval(() => {
    checkForUpdatesNow().catch(() => {});
  }, 4 * 60 * 60 * 1000);
}

// cfcode desktop — Electron shell untuk cfcode (server lokal Go + Web UI).
const { app, BrowserWindow, Menu, Tray, nativeImage, dialog, shell, session, nativeTheme, ipcMain, screen, clipboard, crashReporter } = require("electron");
const { autoUpdater } = require("electron-updater");
const { resolveWindowBounds } = require("./window-bounds");
const { setLinuxAutostart } = require("./autostart");
const { spawn } = require("child_process");
const crypto = require("crypto");
const path = require("path");
const fs = require("fs");
const net = require("net");
const http = require("http");
const https = require("https");
const { pipeline } = require("stream/promises");

// Crash reporter lokal (tanpa upload): dump disimpan di userData/Crashpad.
try {
  crashReporter.start({ uploadToServer: false, compress: false });
} catch (_) {}

// Multi-sesi: maksimal 2 jendela, masing-masing dengan server cfcode sendiri
// (state percakapan terpisah). Jendela pertama memakai port tersimpan; jendela
// kedua memilih port acak tanpa menimpa port tersimpan.
const MAX_SESSIONS = 2;
const sessions = [];
let focusedSession = null;
let connectorOwner = null;
let splash = null;
let updaterWired = false;
let shuttingDown = false;
let quitDone = false;
let quittingForUpdate = false; // dipakai konfirmasi quit dari banner update
const MAX_RECOVERY_ATTEMPTS = 3;
// Semua proses `cfcode web` yang pernah di-spawn (termasuk yang lahir dari
// restart/pemulihan) supaya saat app keluar tidak ada yang tertinggal.
const liveProcs = new Set();

// Jaring pengaman main process: jangan tinggalkan server lokal yatim saat crash.
process.on("uncaughtException", (err) => {
  log("uncaughtException: " + ((err && err.stack) || err));
  for (const p of liveProcs) {
    try { p.kill("SIGKILL"); } catch (_) {}
  }
  try { dialog.showErrorBox("cfcode", "Kesalahan tak terduga: " + (err && err.message)); } catch (_) {}
  app.exit(1);
});
process.on("unhandledRejection", (err) => {
  log("unhandledRejection: " + ((err && err.stack) || err));
});

// ---------- pengaturan desktop (tray, close-to-tray, autostart) ----------
let tray = null;
const desktopSettings = { closeToTray: true, autostart: false };

function desktopSettingsFile() {
  return path.join(app.getPath("userData"), "desktop-settings.json");
}
function loadDesktopSettings() {
  try {
    const j = JSON.parse(fs.readFileSync(desktopSettingsFile(), "utf8")) || {};
    if (typeof j.closeToTray === "boolean") desktopSettings.closeToTray = j.closeToTray;
    if (typeof j.autostart === "boolean") desktopSettings.autostart = j.autostart;
  } catch (_) {}
}
function saveDesktopSettings() {
  try {
    fs.writeFileSync(desktopSettingsFile(), JSON.stringify(desktopSettings));
  } catch (_) {}
}

// Autostart saat login: Windows/macOS lewat login item Electron, Linux lewat
// ~/.config/autostart/cfcode.desktop.
function applyAutostart(enabled) {
  desktopSettings.autostart = !!enabled;
  saveDesktopSettings();
  try {
    if (process.platform === "linux") {
      setLinuxAutostart(app.getPath("appData"), process.env.APPIMAGE || process.execPath, !!enabled);
      return true;
    }
    app.setLoginItemSettings({ openAtLogin: !!enabled, path: process.execPath, args: [] });
    return true;
  } catch (e) {
    log("autostart gagal: " + (e && e.message));
    return false;
  }
}

function trayImage() {
  try {
    let img = nativeImage.createFromPath(path.join(__dirname, "build", "icon.png"));
    if (img.isEmpty()) return null;
    const size = process.platform === "darwin" ? 18 : 22;
    img = img.resize({ width: size, height: size });
    return img;
  } catch (_) {
    return null;
  }
}

function showMainWindow() {
  const alive = (s) => s && s.win && !s.win.isDestroyed();
  const s = alive(focusedSession) ? focusedSession : sessions.find(alive);
  if (!s) {
    openSession().then((ns) => {
      if (alive(ns)) { try { ns.win.show(); ns.win.focus(); } catch (_) {} }
    }).catch((e) => log("gagal buka sesi: " + (e && e.message)));
    return;
  }
  try {
    if (s.win.isMinimized()) s.win.restore();
    s.win.show();
    s.win.focus();
  } catch (_) {}
}

function buildTrayMenu() {
  return Menu.buildFromTemplate([
    { label: "Buka cfcode", click: () => showMainWindow() },
    { label: "Jendela baru", click: () => openSession(true).catch((e) => log("gagal buka sesi: " + e.message)) },
    { type: "separator" },
    {
      label: "Jalankan saat login",
      type: "checkbox",
      checked: !!desktopSettings.autostart,
      click: (item) => { applyAutostart(item.checked); refreshTray(); },
    },
    {
      label: "Tutup jendela ke tray",
      type: "checkbox",
      checked: !!desktopSettings.closeToTray,
      click: (item) => { desktopSettings.closeToTray = !!item.checked; saveDesktopSettings(); refreshTray(); },
    },
    { type: "separator" },
    { label: "Periksa pembaruan…", click: () => checkUpdatesManual().catch(() => {}) },
    { label: "Keluar", click: () => { app.isQuitting = true; app.quit(); } },
  ]);
}

function refreshTray() {
  if (!tray) return;
  try { tray.setContextMenu(buildTrayMenu()); } catch (_) {}
}

function createTray() {
  if (tray) return;
  try {
    const img = trayImage();
    if (!img) {
      log("tray tidak dibuat: ikon tidak ditemukan");
      return;
    }
    tray = new Tray(img);
    tray.setToolTip("cfcode — coding agent CFrouter");
    tray.on("click", () => { if (process.platform !== "darwin") showMainWindow(); });
    tray.on("double-click", () => showMainWindow());
    refreshTray();
    log("tray aktif");
  } catch (e) {
    log("tray tidak tersedia: " + (e && e.message));
    tray = null;
  }
}

// sessionForEvent: sesi pemilik event IPC ini, hanya bila frame pengirim
// berasal dari origin server sesi tersebut (defense-in-depth bila renderer kena XSS).
function sessionForEvent(ev) {
  const s = sessions.find((x) => x.win && !x.win.isDestroyed() && x.win.webContents === ev.sender);
  if (!s) return null;
  try {
    const frame = ev.senderFrame;
    if (!frame || !frame.url) return null;
    if (new URL(frame.url).origin !== s.origin) return null;
  } catch (_) {
    return null;
  }
  return s;
}

function dialogParent() {
  if (focusedSession && focusedSession.win && !focusedSession.win.isDestroyed()) return focusedSession.win;
  for (const s of sessions) if (s.win && !s.win.isDestroyed()) return s.win;
  return splash || undefined;
}

function mainLogFile() {
  try {
    return path.join(app.getPath("userData"), "cfcode-main.log");
  } catch (_) {
    return "";
  }
}

function log(msg) {
  try {
    const line = `[${new Date().toISOString()}] [cfcode] ${msg}`;
    console.log(line);
    const f = mainLogFile();
    if (f) {
      try {
        if (fs.existsSync(f) && fs.statSync(f).size > 1024 * 1024) fs.truncateSync(f, 0);
        const fd = fs.openSync(f, "a", 0o600);
        try {
          fs.writeSync(fd, line + "\n");
        } finally {
          fs.closeSync(fd);
        }
        try { fs.chmodSync(f, 0o600); } catch (_) {}
      } catch (_) {}
    }
  } catch (_) {}
}

// ensureWritableDir: folder ada + bisa ditulis (probe file kecil lalu dihapus).
function ensureWritableDir(dir) {
  if (!dir || typeof dir !== "string") return false;
  try {
    fs.mkdirSync(dir, { recursive: true });
    const probe = path.join(dir, `.cfcode-write-${process.pid}-${Date.now()}`);
    fs.writeFileSync(probe, "");
    fs.unlinkSync(probe);
    return true;
  } catch (_) {
    return false;
  }
}

function freePort() {
  return new Promise((resolve, reject) => {
    const srv = net.createServer();
    srv.once("error", reject);
    srv.listen(0, "127.0.0.1", () => {
      const port = srv.address().port;
      srv.close(() => resolve(port));
    });
  });
}

// Port stabil: origin (http://127.0.0.1:PORT) harus tetap antar-launch supaya
// localStorage (tema, sidebar ciut) dan service worker tidak hilang.
function portFile() {
  return path.join(app.getPath("userData"), "port");
}
function portFree(port) {
  return new Promise((resolve) => {
    const srv = net.createServer();
    srv.once("error", () => resolve(false));
    srv.listen(port, "127.0.0.1", () => srv.close(() => resolve(true)));
  });
}
async function pickPort(preferSaved = true) {
  let saved = 0;
  if (preferSaved) {
    try {
      saved = parseInt(fs.readFileSync(portFile(), "utf8").trim(), 10);
    } catch (_) {}
  }
  if (preferSaved && Number.isInteger(saved) && saved >= 1024 && saved < 65536) {
    // Port tersimpan bisa masih dipegang proses cfcode lama yang sedang keluar;
    // beri waktu sebentar sebelum pindah ke port acak (origin harus stabil).
    for (let i = 0; i < 10; i++) {
      if (await portFree(saved)) return saved;
      await new Promise((r) => setTimeout(r, 300));
    }
  }
  for (let i = 0; i < 60; i++) {
    const p = 20000 + Math.floor(Math.random() * 40000);
    if (await portFree(p)) return p;
  }
  return freePort();
}

// Di app terpaket, binary WAJIB dari resources (jangan jatuh ke PATH — PATH hijack).
function serverBinary() {
  const exe = process.platform === "win32" ? "cfcode.exe" : "cfcode";
  if (app.isPackaged) {
    const p = path.join(process.resourcesPath, "cfcode", exe);
    if (fs.existsSync(p)) return p;
    throw new Error("binary cfcode tidak ditemukan di " + p);
  }
  const candidates = [
    path.join(__dirname, "..", "dist", `cfcode-${process.platform === "win32" ? "windows" : process.platform}-${process.arch === "x64" ? "amd64" : process.arch}${process.platform === "win32" ? ".exe" : ""}`),
    path.join(__dirname, "..", "dist", exe),
  ];
  for (const c of candidates) if (fs.existsSync(c)) return c;
  throw new Error("binary cfcode (dev) tidak ditemukan di dist/");
}

function getJSON(port, token, timeoutMs = 800) {
  return new Promise((resolve, reject) => {
    const req = http.get(
      { host: "127.0.0.1", port, path: "/api/config", timeout: timeoutMs, headers: { "X-Cfcode-Token": token } },
      (res) => {
        let body = "";
        res.setEncoding("utf8");
        res.on("data", (d) => {
          if (body.length < 8192) body += d;
        });
        res.on("end", () => {
          if (res.statusCode !== 200) return reject(new Error("HTTP " + res.statusCode));
          try {
            resolve(JSON.parse(body));
          } catch (e) {
            reject(e);
          }
        });
        res.on("error", reject);
      }
    );
    req.on("error", reject);
    req.on("timeout", () => {
      req.destroy(new Error("timeout"));
    });
  });
}

async function waitForServer(port, token, timeoutMs = 30000) {
  const deadline = Date.now() + timeoutMs;
  let lastErr = null;
  while (Date.now() < deadline) {
    try {
      const meta = await getJSON(port, token);
      if (meta && meta.app === "cfcode") return;
      lastErr = new Error("respons bukan dari cfcode");
    } catch (e) {
      lastErr = e;
    }
    await new Promise((r) => setTimeout(r, 150));
  }
  throw lastErr || new Error("server lokal tidak merespons");
}

function serverLogPath() {
  return path.join(app.getPath("userData"), "cfcode-server.log");
}

function openLogFile() {
  const logFile = serverLogPath();
  try {
    const st = fs.statSync(logFile);
    if (st.size > 2 * 1024 * 1024) fs.truncateSync(logFile, 0);
  } catch (_) {}
  try { fs.chmodSync(logFile, 0o600); } catch (_) {}
  return logFile;
}

function workspaceDir() {
  const settingsFile = path.join(app.getPath("userData"), "workspace.json");
  let saved = "";
  try {
    saved = JSON.parse(fs.readFileSync(settingsFile, "utf8")).workspace || "";
  } catch (_) {}
  const override = process.env.CFCODE_WORKSPACE;
  const fallback = path.join(app.getPath("home"), "cfcode-workspace");
  const candidates = [override && override.trim(), saved, fallback].filter(Boolean);
  for (const dir of candidates) {
    if (ensureWritableDir(dir)) {
      if (dir !== saved && dir !== override) {
        if (saved || override) log("workspace tersimpan tidak bisa dipakai, pindah ke " + dir);
        saveWorkspace(dir);
      }
      return dir;
    }
    log("workspace tidak bisa dipakai (lewati): " + dir);
  }
  return fallback;
}

// folderArg: dukungan `cfcode-desktop /path/kerja` (hanya app terpaket).
function folderArg() {
  if (!app.isPackaged) return "";
  for (const a of process.argv.slice(1)) {
    if (!a || a.startsWith("-")) continue;
    try {
      if (fs.statSync(a).isDirectory()) return path.resolve(a);
    } catch (_) {}
  }
  return "";
}

function windowStateFile() {
  return path.join(app.getPath("userData"), "window.json");
}
// displayWorkAreas: workArea semua layar, display utama lebih dulu. Dipakai
// untuk memvalidasi posisi jendela tersimpan (monitor bisa dicabut/berubah).
function displayWorkAreas() {
  try {
    const primary = screen.getPrimaryDisplay();
    const all = screen.getAllDisplays();
    const rest = all.filter((d) => !primary || d.id !== primary.id);
    return [primary, ...rest].filter(Boolean).map((d) => ({ workArea: d.workArea }));
  } catch (_) {
    return [];
  }
}

function loadWindowState() {
  let saved = {};
  try {
    saved = JSON.parse(fs.readFileSync(windowStateFile(), "utf8")) || {};
  } catch (_) {}
  const bounds = resolveWindowBounds(saved, displayWorkAreas());
  return { ...bounds, maximized: !!saved.maximized };
}
function saveWindowState(win) {
  if (!win || win.isDestroyed()) return;
  try {
    if (win.isMinimized()) return; // bounds saat minimize tidak mewakili posisi normal
    const maximized = win.isMaximized();
    const b = maximized ? win.getNormalBounds() : win.getBounds();
    fs.writeFileSync(windowStateFile(), JSON.stringify({ ...b, maximized }));
  } catch (_) {}
}

function saveWorkspace(dir) {
  try {
    fs.writeFileSync(path.join(app.getPath("userData"), "workspace.json"), JSON.stringify({ workspace: dir }));
  } catch (_) {}
}

function waitExit(proc, ms) {
  return new Promise((resolve) => {
    if (!proc || proc.exitCode !== null || proc.signalCode !== null) return resolve(true);
    const onExit = () => { clearTimeout(t); resolve(true); };
    const t = setTimeout(() => { proc.removeListener("exit", onExit); resolve(false); }, ms);
    proc.once("exit", onExit);
  });
}

// Hentikan satu proses server: SIGTERM lalu SIGKILL bila perlu.
// expectedStop menandai proses itu memang dihentikan sengaja (bukan crash),
// supaya listener exit-nya tidak memicu dialog error/app.quit.
function readLocalServerVersion(sess) {
  return new Promise((resolve, reject) => {
    const req = http.get({ hostname: "127.0.0.1", port: sess.port, path: "/api/config", headers: { "X-Cfcode-Token": sess.token }, timeout: 2500 }, (res) => {
      let body = ""; res.setEncoding("utf8"); res.on("data", (chunk) => { body += chunk; if (body.length > 65536) req.destroy(new Error("respons diagnostik terlalu besar")); });
      res.on("end", () => { if (res.statusCode !== 200) return reject(new Error("HTTP " + res.statusCode)); try { const j = JSON.parse(body); resolve(String(j.version || "tidak diketahui")); } catch (_) { reject(new Error("respons versi tidak valid")); } });
    });
    req.on("timeout", () => req.destroy(new Error("timeout"))); req.on("error", reject);
  });
}

// postServerJSON: kirim POST JSON ke server lokal satu sesi (pakai token sesi).
function postServerJSON(sess, urlPath, body, timeoutMs = 3000) {
  return new Promise((resolve, reject) => {
    const data = Buffer.from(JSON.stringify(body || {}));
    const req = http.request(
      {
        host: "127.0.0.1",
        port: sess.port,
        path: urlPath,
        method: "POST",
        timeout: timeoutMs,
        headers: { "Content-Type": "application/json", "Content-Length": data.length, "X-Cfcode-Token": sess.token },
      },
      (res) => {
        let out = "";
        res.setEncoding("utf8");
        res.on("data", (d) => { if (out.length < 4096) out += d; });
        res.on("end", () => {
          if (res.statusCode !== 200) return reject(new Error("HTTP " + res.statusCode));
          try { resolve(JSON.parse(out || "{}")); } catch (e) { reject(e); }
        });
        res.on("error", reject);
      }
    );
    req.on("error", reject);
    req.on("timeout", () => req.destroy(new Error("timeout")));
    req.end(data);
  });
}

// setConnectorsActive: nyalakan/matikan poller connector satu server sesi.
async function setConnectorsActive(target, enabled, tries = 1) {
  for (let i = 0; i < tries; i++) {
    try {
      await postServerJSON(target, "/api/connectors/active", { enabled: !!enabled });
      return true;
    } catch (e) {
      if (i === tries - 1) return false;
      await new Promise((r) => setTimeout(r, 400));
    }
  }
  return false;
}

async function stopServerProc(proc, expectedStop = true) {
  if (!proc) return;
  if (expectedStop) proc.expectedStop = true;
  try { proc.kill(); } catch (_) {}
  if (await waitExit(proc, 4000)) return;
  try { proc.kill("SIGKILL"); } catch (_) {}
  await waitExit(proc, 2000);
}

// spawnServer menjalankan satu proses `cfcode web` di workspace tertentu.
async function spawnServer(ws, preferSavedPort, connectorsEnabled = false, reuse = null) {
  if (shuttingDown) throw new Error("aplikasi sedang keluar");
  const port = await pickPort(preferSavedPort);
  const token = crypto.randomBytes(24).toString("hex");
  const nonce = crypto.randomBytes(16).toString("hex");
  const bin = serverBinary();
  const logFile = openLogFile();
  const fd = fs.openSync(logFile, "a", 0o600);
  let proc;
  try {
    proc = spawn(bin, ["web", "--port", `127.0.0.1:${port}`], {
      cwd: ws,
      windowsHide: true,
      // stdin PIPE: Go (CFCODE_DESKTOP=1) memantau EOF stdin; kalau main
      // process mati, pipe tertutup dan server lokal ikut berhenti (tidak yatim).
      stdio: ["pipe", fd, fd],
      env: { ...process.env, CFCODE_WEB_TOKEN: token, CFCODE_ONCE_NONCE: nonce, CFCODE_DESKTOP: "1", CFCODE_CONNECTORS_DISABLED: connectorsEnabled ? "" : "1" },
    });
    if (proc.stdin) proc.stdin.on("error", () => {});
  } finally {
    try { fs.closeSync(fd); } catch (_) {}
  }
  // `sess` = objek sementara selama startup. Setelah server terbukti hidup,
  // isinya dipindah ke objek sesi kanonik (`reuse`, yang tercatat di `sessions[]`)
  // supaya listener exit selalu memegang objek yang sama — bukan salinan lepas.
  const sess = { proc, port, token, nonce, origin: `http://127.0.0.1:${port}`, workspace: ws, win: reuse ? reuse.win : null, preferSaved: !!preferSavedPort, closed: reuse ? !!reuse.closed : false, recoveryFailures: 0 };
  let live = sess;
  liveProcs.add(proc);
  proc.once("exit", () => liveProcs.delete(proc));
  proc.once("error", () => liveProcs.delete(proc));
  proc.expectedStop = true;
  let failStart;
  const startFailed = new Promise((_, reject) => { failStart = reject; });
  startFailed.catch(() => {});
  proc.on("error", (err) => {
    // Jangan telan error spawn (ENOENT/EACCES): expectedStop bernilai true
    // selama startup, jadi error harus tetap dilaporkan & menggagalkan start.
    log("server lokal error: " + (err && err.message));
    failStart(err);
  });
  proc.on("exit", (code) => {
    if (proc.expectedStop) {
      failStart(new Error("server lokal berhenti (exit " + code + ")"));
      return;
    }
    if (shuttingDown) return;
    log("server sesi berhenti tak terduga (exit " + code + ")");
    const s = live;
    if (s.closed) return;
    if (s.win && !s.win.isDestroyed()) {
      s.serverStopped = true;
      try { s.win.webContents.send("cfcode:server-status", { status: "stopped", code, message: "Server lokal berhenti" }); } catch (_) {}
      scheduleRecovery(s, proc, 900);
    } else if (sessions.length <= 1) {
      app.quit();
    }
  });
  try {
    await Promise.race([waitForServer(port, token), startFailed]);
  } catch (err) {
    await stopServerProc(proc);
    throw err;
  }
  proc.expectedStop = false;
  // Port file ditulis SETELAH server terbukti hidup: origin lama tidak boleh
  // ditinggalkan cuma karena port-nya sempat dipakai proses lain.
  if (preferSavedPort) {
    try { fs.writeFileSync(portFile(), String(port)); } catch (_) {}
  }
  if (reuse) {
    const closedNow = !!reuse.closed;
    Object.assign(reuse, sess, { closed: closedNow });
    live = reuse;
    return reuse;
  }
  return sess;
}

// scheduleRecovery: buang waktu sebentar lalu coba hidupkan server sesi yang
// crash; gagal → coba lagi (maks MAX_RECOVERY_ATTEMPTS) dengan jeda bertambah.
function scheduleRecovery(sess, proc, delayMs) {
  if (sess.recoveryTimer) clearTimeout(sess.recoveryTimer);
  sess.recoveryTimer = setTimeout(async () => {
    sess.recoveryTimer = null;
    if (shuttingDown || sess.closed || sess.proc !== proc || !sess.serverStopped) return;
    if (!sess.win || sess.win.isDestroyed()) return;
    if (await restartSession(sess, sess.workspace)) {
      sess.serverStopped = false;
      sess.recoveryFailures = 0;
      try { sess.win.webContents.send("cfcode:server-status", { status: "recovered", message: "Server lokal tersambung kembali" }); } catch (_) {}
      return;
    }
    if (shuttingDown || sess.closed || !sess.win || sess.win.isDestroyed()) return;
    sess.recoveryFailures = (sess.recoveryFailures || 0) + 1;
    if (sess.recoveryFailures <= MAX_RECOVERY_ATTEMPTS) {
      const msg = `Server lokal berhenti — mencoba menyambungkan kembali (${sess.recoveryFailures}/${MAX_RECOVERY_ATTEMPTS})…`;
      try { sess.win.webContents.send("cfcode:server-status", { status: "stopped", message: msg }); } catch (_) {}
      scheduleRecovery(sess, proc, 1500 * sess.recoveryFailures);
      return;
    }
    try {
      sess.win.webContents.send("cfcode:server-status", { status: "failed", message: "Server lokal gagal dijalankan ulang — buka Profil lalu pilih Restart server lokal." });
    } catch (_) {}
  }, delayMs);
  if (sess.recoveryTimer.unref) sess.recoveryTimer.unref();
}

// restartSession: ganti server satu sesi (workspace sama / baru). Pemanggil
// bersamaan untuk workspace yang SAMA berbagi promise (tidak pernah dua server
// hidup untuk satu sesi); permintaan dengan workspace berbeda antre sesudahnya.
function restartSession(sess, ws) {
  if (sess._restartPromise) {
    if (sess._restartWs === ws) return sess._restartPromise;
    return sess._restartPromise.catch(() => false).then(() => restartSession(sess, ws));
  }
  sess._restartWs = ws;
  sess._restartPromise = doRestartSession(sess, ws).finally(() => {
    sess._restartPromise = null;
    sess._restartWs = null;
  });
  return sess._restartPromise;
}

async function doRestartSession(sess, ws) {
  if (sess.closed || shuttingDown) return false;
  try {
    if (sess.proc && sess.proc.exitCode === null && sess.proc.signalCode === null) await stopServerProc(sess.proc);
    if (sess.closed || shuttingDown) return false;
    let next;
    try {
      next = await spawnServer(ws, !!sess.preferSaved, sess === connectorOwner, sess);
    } catch (err) {
      log("restart sesi gagal: " + (err && err.message));
      if (sess.closed || shuttingDown) return false;
      next = await spawnServer(ws, !!sess.preferSaved, sess === connectorOwner, sess);
    }
    // Jendela bisa ditutup / app keluar saat restart masih berjalan: server
    // pengganti tidak boleh tertinggal sebagai proses yatim.
    if (sess.closed || shuttingDown || !sess.win || sess.win.isDestroyed()) {
      log("restart dibatalkan: sesi sudah ditutup, server pengganti dihentikan");
      await stopServerProc(next.proc, true);
      return false;
    }
    // Objek `next` dipegang listener exit proses baru: ikat ke jendela yang
    // sama supaya crash berikutnya tetap bisa recovery (bukan app.quit).
    next.win = sess.win;
    next.serverStopped = false;
    sess.proc = next.proc;
    sess.port = next.port;
    sess.token = next.token;
    sess.nonce = next.nonce;
    sess.origin = next.origin;
    sess.workspace = ws;
    sess.serverStopped = false;
    sess.recoveryFailures = 0;
    sess.win.loadURL(`${sess.origin}/?n=${sess.nonce}`).catch(() => {});
    return true;
  } catch (err) {
    log("restart sesi gagal total: " + (err && err.message));
    // Restart manual/buka-folder bisa gagal saat server lama sudah dihentikan:
    // jangan tinggalkan sesi sebagai shell mati — jalankan state machine recovery
    // (satu timer saja; penghitung percobaan tetap dipakai supaya berhenti).
    if (!shuttingDown && !sess.closed && sess.win && !sess.win.isDestroyed() && !sess.recoveryTimer) {
      sess.serverStopped = true;
      scheduleRecovery(sess, sess.proc, 900);
    }
    return false;
  }
}

// Pilih folder kerja untuk sesi yang sedang fokus.
let pickWorkspaceBusy = false;
async function pickWorkspace() {
  if (pickWorkspaceBusy) return;
  const sess = focusedSession || sessions[0];
  if (!sess) return;
  pickWorkspaceBusy = true;
  try {
    const res = await dialog.showOpenDialog(dialogParent(), { properties: ["openDirectory", "createDirectory"] });
    if (res.canceled || !res.filePaths.length) return;
    if (sess.closed) return;
    const chosen = res.filePaths[0];
    if (!ensureWritableDir(chosen)) {
      log("folder kerja tidak bisa ditulis: " + chosen);
      await dialog.showMessageBox(dialogParent(), {
        type: "error",
        title: "cfcode",
        message: "Folder kerja tidak bisa ditulis",
        detail: chosen + "\n\nPilih folder lain atau periksa izin akses.",
      });
      return;
    }
    const prev = sess.workspace || workspaceDir();
    const ok = await restartSession(sess, chosen);
    if (sess.closed) return;
    if (ok) {
      saveWorkspace(chosen);
    } else {
      saveWorkspace(prev);
      const recovered = await restartSession(sess, prev);
      if (sess.closed) return;
      await dialog.showMessageBox(dialogParent(), {
        type: "error",
        title: "cfcode",
        message: recovered ? "Gagal pindah folder kerja — dikembalikan ke folder sebelumnya" : "Gagal memuat ulang server lokal",
        detail: "Folder: " + chosen + "\nFolder sebelumnya: " + prev,
      });
    }
  } finally {
    pickWorkspaceBusy = false;
  }
}

async function checkUpdatesManual() {
  const st = await checkForUpdatesNow();
  if (st.status === "up-to-date") {
    dialog.showMessageBox(dialogParent(), { title: "cfcode", message: `Sudah versi terbaru (${app.getVersion()}).` });
  } else if (st.status === "error") {
    dialog.showMessageBox(dialogParent(), { type: "error", title: "cfcode", message: "Gagal memeriksa pembaruan: " + (st.message || "") });
  }
  // status available/downloading/downloaded ditampilkan di banner dalam app
}

function iconPath() {
  const p = path.join(__dirname, "build", "icon.png");
  return fs.existsSync(p) ? p : undefined;
}

// Splash memakai data: URL → Chromium menolak subresource file:// dari origin
// opaque, jadi ikon harus ditanam sebagai data URI base64.
function iconDataUri() {
  try {
    const p = path.join(__dirname, "build", "icon.png");
    if (!fs.existsSync(p)) return "";
    return `<img src="data:image/png;base64,${fs.readFileSync(p).toString("base64")}" alt="cfcode">`;
  } catch (_) {
    return "";
  }
}

// Palet mengikuti tema cfrouter.com (sama dengan Web UI): terang krem gading,
// gelap #0a0a0a, aksen ember #ff6b00. Dipilih dari tema sistem.
function palette() {
  const dark = nativeTheme.shouldUseDarkColors;
  return dark
    ? { bg: "#0a0a0a", text: "#fafafa", sub: "#a3a3a3", bar: "rgba(255,255,255,.13)", accent: "#ff6b00" }
    : { bg: "#f7f4ec", text: "#141414", sub: "#6f6a5f", bar: "rgba(20,20,20,.14)", accent: "#ff6b00" };
}

function createSplash() {
  const c = palette();
  splash = new BrowserWindow({
    width: 360,
    height: 300,
    frame: false,
    transparent: false,
    backgroundColor: c.bg,
    resizable: false,
    show: true,
    alwaysOnTop: true,
    skipTaskbar: false,
    title: "cfcode",
  });
  const html = `<!doctype html><html><head><meta charset="utf-8"><style>
    body{margin:0;height:100vh;background:${c.bg};color:${c.text};
         font-family:-apple-system,BlinkMacSystemFont,"Segoe UI","Helvetica Neue",Helvetica,Arial,sans-serif;
         display:flex;flex-direction:column;align-items:center;justify-content:center;gap:14px}
    img{width:104px;height:104px;border-radius:24px}
    .name{display:inline-flex;align-items:baseline;gap:10px;font-family:-apple-system,BlinkMacSystemFont,"Segoe UI","Helvetica Neue",Helvetica,Arial,sans-serif;font-size:30px;letter-spacing:-.03em;font-weight:600;color:${c.text}}
    .name i{display:block;width:8px;height:8px;margin-bottom:4px;background:${c.accent}}
    .sub{font-size:12px;color:${c.sub}}
    .bar{width:150px;height:3px;border-radius:2px;background:${c.bar};overflow:hidden}
    .bar i{display:block;width:40%;height:100%;background:${c.accent};animation:slide 1.1s ease-in-out infinite}
    @keyframes slide{0%{transform:translateX(-100%)}100%{transform:translateX(350%)}}
  </style></head><body>
    ${iconDataUri()}
    <div class="name">cfcode<i></i></div>
    <div class="sub">menyiapkan ruang kerja…</div>
    <div class="bar"><i></i></div>
  </body></html>`;
  splash.loadURL("data:text/html;charset=utf-8," + encodeURIComponent(html));
  splash.on("closed", () => {
    splash = null;
  });
}

function showAbout() {
  dialog
    .showMessageBox(dialogParent(), {
      type: "info",
      title: "Tentang cfcode",
      message: "cfcode " + app.getVersion(),
      detail: "Coding agent untuk CFrouter — berjalan di perangkat Anda.\nElectron " + process.versions.electron,
      buttons: ["OK", "Buka halaman rilis"],
      defaultId: 0,
      cancelId: 0,
    })
    .then((r) => {
      if (r.response === 1) shell.openExternal("https://github.com/cfrouter/cfcode/releases/latest");
    })
    .catch(() => {});
}

function openProfileInWindow(retries = 0) {
  const sess = focusedSession || sessions[0];
  if (!sess || !sess.win) return;
  sess.win.webContents
    .executeJavaScript("window.__cfcodeOpenProfile && window.__cfcodeOpenProfile()")
    .then((opened) => {
      // app.js belum siap (menu dipakai saat splash/pertama load): coba lagi,
      // jangan no-op diam-diam — batas 8×300ms lalu log.
      if (!opened && retries < 8 && !sess.win.isDestroyed()) {
        setTimeout(() => openProfileInWindow(retries + 1), 300);
      } else if (!opened) {
        log("menu Profil: __cfcodeOpenProfile tidak tersedia di renderer");
      }
    })
    .catch((e) => log("menu Profil gagal: " + (e && e.message)));
}

function createSessionWindow(sess) {
  const wsState = loadWindowState();
  const idx = sessions.length;
  const areas = displayWorkAreas();
  const shifted = idx > 0 ? { x: wsState.x + idx * 24, y: wsState.y + idx * 24, width: wsState.width, height: wsState.height } : wsState;
  const bounds = resolveWindowBounds(shifted, areas);
  const opts = {
    width: bounds.width,
    height: bounds.height,
    x: bounds.x,
    y: bounds.y,
    minWidth: 900,
    minHeight: 600,
    backgroundColor: palette().bg,
    title: "cfcode",
    icon: iconPath(),
    autoHideMenuBar: true,
    show: false,
    webPreferences: {
      contextIsolation: true,
      nodeIntegration: false,
      sandbox: true,
      spellcheck: false,
      preload: path.join(__dirname, "preload.js"),
    },
  };
  const win = new BrowserWindow(opts);
  sess.win = win;
  const sameOrigin = (raw) => {
    try {
      return !!sess.origin && new URL(raw).origin === sess.origin;
    } catch (_) {
      return false;
    }
  };
  win.once("ready-to-show", () => {
    if (splash) {
      try { splash.close(); } catch (_) {}
      splash = null;
    }
    if (wsState.maximized) win.maximize();
    win.show();
  });
  win.on("focus", () => { focusedSession = sess; });
  win.on("close", (e) => {
    saveWindowState(win);
    // Tutup jendela = sembunyikan ke tray: server lokal, connector, dan tugas
    // otomatis tetap hidup. "Keluar" dari tray/menu yang benar-benar berhenti.
    if (!app.isQuitting && desktopSettings.closeToTray && tray) {
      e.preventDefault();
      try { win.hide(); } catch (_) {}
      log("jendela ditutup → disembunyikan ke tray");
    } else {
      log("jendela ditutup (quit) quitting=" + !!app.isQuitting + " closeToTray=" + desktopSettings.closeToTray + " tray=" + !!tray);
    }
  });
  win.on("closed", () => {
    sess.closed = true;
    sess.win = null;
    sess.serverStopped = false;
    if (sess.recoveryTimer) { clearTimeout(sess.recoveryTimer); sess.recoveryTimer = null; }
    const i = sessions.indexOf(sess);
    if (i >= 0) sessions.splice(i, 1);
    if (focusedSession === sess) focusedSession = sessions[0] || null;
    if (connectorOwner === sess) {
      connectorOwner = null;
      const next = sessions[0];
      (async () => {
        // Poller owner lama dimatikan LEBIH DULU: dua proses dengan connector
        // aktif = dua long-poll Telegram (409 / balasan ganda).
        await setConnectorsActive(sess, false);
        if (next && next.win && !next.win.isDestroyed()) {
          // Kepemilikan dicatat hanya setelah server jendela tersisa benar-benar
          // menerima enable (bisa gagal saat server-nya sedang restart).
          if (await setConnectorsActive(next, true, 2)) {
            connectorOwner = next;
            log("connector dipindah ke jendela tersisa");
          } else {
            log("handoff connector gagal: server jendela tersisa tidak menerima enable");
          }
        }
        await stopServerProc(sess.proc, true).catch(() => {});
      })();
    } else {
      stopServerProc(sess.proc, true).catch(() => {});
    }
    if (sessions.length === 0) app.quit();
  });
  win.webContents.setWindowOpenHandler(({ url }) => {
    if (/^https?:\/\//.test(url) && !sameOrigin(url)) shell.openExternal(url);
    return { action: "deny" };
  });
  win.webContents.on("will-navigate", (event, url) => {
    if (!sameOrigin(url)) {
      event.preventDefault();
      if (/^https?:\/\//.test(url)) shell.openExternal(url);
    }
  });
  win.webContents.on("did-finish-load", () => {
    sess.loadRetries = 0;
    try { win.webContents.send("cfcode:update-status", updateState); } catch (_) {}
  });
  // Renderer mati (OOM/crash) → muat ulang jendela, jangan biarkan layar mati.
  win.webContents.on("render-process-gone", (_ev, details) => {
    if (!details || details.reason === "clean-exit") return;
    log("renderer berhenti (" + details.reason + "), memuat ulang jendela");
    if (sess.win !== win) return;
    setTimeout(() => {
      if (sess.win === win && !win.isDestroyed()) { try { win.reload(); } catch (_) {} }
    }, 600);
  });
  win.webContents.on("did-fail-load", (_ev, errorCode, errorDescription, _url, isMainFrame) => {
    if (!isMainFrame || errorCode === -3) return; // -3 = ERR_ABORTED (navigasi diganti)
    if (sess.win !== win || win.isDestroyed()) return;
    sess.loadRetries = (sess.loadRetries || 0) + 1;
    log("gagal memuat UI: " + errorDescription + " (percobaan " + sess.loadRetries + ")");
    if (sess.loadRetries > 5) {
      try { win.webContents.send("cfcode:server-status", { status: "failed", message: "UI gagal dimuat — buka Profil lalu pilih Restart server lokal." }); } catch (_) {}
      return;
    }
    setTimeout(() => {
      if (sess.win !== win || win.isDestroyed()) return;
      const alive = sess.proc && sess.proc.exitCode === null && sess.proc.signalCode === null;
      if (alive) win.loadURL(`${sess.origin}/?n=${sess.nonce}`).catch(() => {});
    }, 800);
  });
  win.loadURL(`${sess.origin}/?n=${sess.nonce}`).catch(() => {});
  focusedSession = sess;
}

// openSession membuka jendela baru dengan server cfcode sendiri (maks 2).
// explicit=true (menu/tray) → beri tahu user bila batas 2 jendela tercapai.
let openSessionBusy = false;
let openSessionPromise = null;
async function openSession(explicit = false) {
  // Spawn server bisa memakan sampai ~30 detik; permintaan yang datang saat
  // spawn berjalan DIANTREKAN, bukan dibuang diam-diam (dulu Ctrl+Shift+N
  // saat splash = tidak terjadi apa-apa tanpa pesan).
  if (openSessionBusy && openSessionPromise) {
    try { await openSessionPromise; } catch (_) {}
    if (sessions.length >= MAX_SESSIONS && !explicit) return null;
  }
  if (openSessionBusy && explicit) {
    try {
      dialog.showMessageBox(dialogParent(), {
        type: "info",
        title: "cfcode",
        message: "Sesi sedang disiapkan",
        detail: "Server lokal masih menjalankan sesi sebelumnya — coba lagi sebentar.",
      }).catch(() => {});
    } catch (_) {}
    return null;
  }
  if (openSessionBusy) return null;
  openSessionBusy = true;
  openSessionPromise = (async () => {
    try {
      return await doOpenSession(explicit);
    } finally {
      openSessionBusy = false;
      openSessionPromise = null;
    }
  })();
  return openSessionPromise;
}

async function doOpenSession(explicit = false) {
  try {
    if (sessions.length >= MAX_SESSIONS) {
      const target = focusedSession && focusedSession.win ? focusedSession.win : dialogParent();
      if (target && !target.isDestroyed()) {
        if (target.isMinimized && target.isMinimized()) target.restore();
        target.focus && target.focus();
      }
      if (explicit) {
        try {
          dialog.showMessageBox(dialogParent(), {
            type: "info",
            title: "cfcode",
            message: "Maksimal 2 jendela",
            detail: "Tutup salah satu jendela dulu untuk membuka sesi baru.",
          }).catch(() => {});
        } catch (_) {}
      }
      return null;
    }
    const isFirst = sessions.length === 0;
    const ws = workspaceDir();
    const ownsConnectors = isFirst;
    const sess = await spawnServer(ws, isFirst, ownsConnectors);
    if (ownsConnectors) connectorOwner = sess;
    sessions.push(sess);
    createSessionWindow(sess);
    return sess;
  } finally {
    openSessionBusy = false;
  }
}

function buildMenu() {
  const isMac = process.platform === "darwin";
  const appItems = [
    { label: "Jendela baru (sesi baru)", accelerator: "CmdOrCtrl+Shift+N", click: () => openSession(true).catch((e) => log("gagal buka sesi: " + e.message)) },
    { type: "separator" },
    { label: "Profil & pemakaian", click: () => openProfileInWindow() },
    { label: "Pilih folder kerja…", accelerator: "CmdOrCtrl+O", click: () => pickWorkspace().catch((e) => log("pilih folder gagal: " + (e && e.message))) },
    { type: "separator" },
    { label: "Periksa pembaruan…", click: () => checkUpdatesManual().catch((e) => log("periksa pembaruan gagal: " + (e && e.message))) },
    { type: "separator" },
  ];
  if (isMac) {
    appItems.unshift({ role: "about", label: "Tentang cfcode" });
  } else {
    appItems.push({ label: "Tentang cfcode", click: () => showAbout() });
  }
  if (isMac) {
    appItems.push(
      { role: "hide", label: "Sembunyikan cfcode" },
      { role: "hideOthers", label: "Sembunyikan yang lain" },
      { role: "unhide", label: "Tampilkan semua" }
    );
  }
  appItems.push({ type: "separator" }, { role: "quit", label: "Keluar" });

  Menu.setApplicationMenu(
    Menu.buildFromTemplate([
      { label: "cfcode", submenu: appItems },
      {
        label: "Edit",
        submenu: [
          { role: "undo", label: "Urungkan" },
          { role: "redo", label: "Ulangi" },
          { type: "separator" },
          { role: "cut", label: "Potong" },
          { role: "copy", label: "Salin" },
          { role: "paste", label: "Tempel" },
          { role: "selectAll", label: "Pilih semua" },
        ],
      },
      {
        label: "Tampilan",
        submenu: [
          { role: "reload", label: "Muat ulang" },
          { type: "separator" },
          { role: "zoomIn", label: "Perbesar" },
          { role: "zoomOut", label: "Perkecil" },
          { role: "resetZoom", label: "Ukuran normal" },
          { type: "separator" },
          { role: "togglefullscreen", label: "Layar penuh" },
        ],
      },
      {
        label: "Bantuan",
        submenu: [
          { label: "Dokumentasi cfcode", click: () => shell.openExternal("https://cfrouter.com/#cfcode") },
          { label: "Laporkan masalah", click: () => shell.openExternal("https://github.com/cfrouter/cfcode/issues") },
        ],
      },
    ])
  );
}

const gotLock = app.requestSingleInstanceLock();
if (!gotLock) {
  app.quit();
} else {
  app.on("second-instance", (_ev, argv) => {
    // `cfcode-desktop /path` saat app sudah jalan: pakai folder itu untuk
    // sesi yang ada atau buka sesi baru, bukan diabaikan.
    let argDir = "";
    for (const a of Array.isArray(argv) ? argv.slice(1) : []) {
      if (!a || a.startsWith("-")) continue;
      try { if (fs.statSync(a).isDirectory()) { argDir = path.resolve(a); break; } } catch (_) {}
    }
    (async () => {
      // Tanpa argumen folder: kalau semua jendela tersembunyi di tray, tampilkan
      // yang ada dulu daripada membuka sesi baru.
      const anyVisible = sessions.some((s) => s.win && !s.win.isDestroyed() && s.win.isVisible());
      if (!argDir && !anyVisible && sessions.length) { showMainWindow(); return; }
      if (argDir && ensureWritableDir(argDir)) {
        const sess = focusedSession || sessions[0];
        if (sess && !sess.closed) {
          const ok = await restartSession(sess, argDir);
          if (!ok) { log("gagal pindah folder dari second-instance: " + argDir); return; }
          // workspace.json ditulis SETELAH restart terbukti sukses (bila gagal,
          // launch berikutnya tetap membuka folder lama yang sesungguhnya dipakai).
          saveWorkspace(argDir);
          return;
        }
        // Belum ada sesi (startup masih berjalan / openSessionBusy): simpan
        // pilihan folder supaya openSession berikutnya memakainya, bukan dibuang.
        saveWorkspace(argDir);
      }
      await openSession();
    })().catch((e) => log("second-instance gagal: " + (e && e.message)));
  });

  app.whenReady().then(async () => {
    if (process.platform === "win32" && typeof app.setAppUserModelId === "function") {
      app.setAppUserModelId("id.cfrouter.cfcode");
    }
    if (process.platform === "darwin" && typeof app.setAboutPanelOptions === "function") {
      app.setAboutPanelOptions({
        applicationName: "cfcode",
        applicationVersion: app.getVersion(),
        copyright: "Copyright © 2026 CFrouter",
        website: "https://cfrouter.com",
      });
    }
    ipcMain.handle("cfcode:open-workspace", async (ev) => {
      const sess = sessionForEvent(ev);
      if (!sess) return "sesi tidak ditemukan — jendela tidak terikat ke server lokal";
      return shell.openPath(sess.workspace || workspaceDir());
    });
    ipcMain.handle("cfcode:diagnostics", async (ev) => {
      const sess = sessionForEvent(ev);
      if (!sess) return { app_version: app.getVersion(), server_status: "tidak ada sesi" };
      let serverVersion = "tidak diketahui";
      try { serverVersion = await readLocalServerVersion(sess); } catch (e) { serverVersion = "gagal diperiksa: " + e.message; }
      const running = !!(sess.proc && sess.proc.exitCode === null && sess.proc.signalCode === null);
      return { app_version: app.getVersion(), server_version: serverVersion, workspace: sess.workspace, server_status: running ? "berjalan" : "berhenti", log_path: mainLogFile() + " · " + serverLogPath() };
    });
    ipcMain.handle("cfcode:restart-server", async (ev) => {
      const sess = sessionForEvent(ev);
      if (!sess) return { ok: false, error: "sesi tidak ditemukan" };
      try { const ok = await restartSession(sess, sess.workspace || workspaceDir()); return ok ? { ok: true } : { ok: false, error: "restart server lokal gagal—lihat log desktop" }; }
      catch (e) { return { ok: false, error: e.message || "restart gagal" }; }
    });
    // Handler update tetap divalidasi sesi/origin (sama seperti handler lain):
    // renderer tidak boleh memicu cek/unduh/install untuk jendela lain, dan
    // update-install meminta konfirmasi dialog di main process.
    ipcMain.handle("cfcode:update-status", async (ev) => (sessionForEvent(ev) ? updateState : { status: "idle", version: "", percent: 0, message: "", fileName: "", path: "" }));
    ipcMain.handle("cfcode:update-check", async (ev) => {
      if (!sessionForEvent(ev)) return { status: "error", version: "", percent: 0, message: "sesi tidak ditemukan" };
      await checkForUpdatesNow();
      return updateState;
    });
    ipcMain.handle("cfcode:update-download", async (ev) => (sessionForEvent(ev) ? downloadUpdateNow() : { status: "idle" }));
    ipcMain.handle("cfcode:update-install", async (ev) => (sessionForEvent(ev) ? installUpdateNow() : false));
    ipcMain.handle("cfcode:show-workspace", async (ev) => {
      const sess = sessionForEvent(ev);
      if (!sess) return "sesi tidak ditemukan — jendela tidak terikat ke server lokal";
      shell.showItemInFolder(sess.workspace || workspaceDir());
      return "";
    });
    const argDir = folderArg();
    if (argDir && ensureWritableDir(argDir)) saveWorkspace(argDir);
    // Tolak semua permintaan izin kecuali clipboard tulis (tombol Salin kode).
    const allowPerm = (p) => p === "clipboard-sanitized-write" || p === "notifications";
    session.defaultSession.setPermissionRequestHandler((_wc, permission, callback) => callback(allowPerm(permission)));
    session.defaultSession.setPermissionCheckHandler((_wc, permission) => allowPerm(permission));
    loadDesktopSettings();
    createTray();
    if (desktopSettings.autostart) applyAutostart(true);
    buildMenu();
    createSplash();
    try {
      await openSession();
      setTimeout(setupUpdater, 3000);
    } catch (err) {
      if (splash) splash.close();
      dialog.showErrorBox("cfcode", "Gagal membuka aplikasi: " + err.message);
      app.quit();
    }
  });

  app.on("activate", () => {
    if (!sessions.length) openSession().catch((e) => log("gagal buka sesi: " + (e && e.message)));
    else showMainWindow();
  });
  app.on("window-all-closed", () => app.quit());
  app.on("before-quit", () => {
    app.isQuitting = true;
    shuttingDown = true;
    for (const s of sessions) {
      s.closed = true;
      if (s.recoveryTimer) { clearTimeout(s.recoveryTimer); s.recoveryTimer = null; }
      if (s.proc && !s.proc.killed) {
        try { s.proc.kill(); } catch (_) {}
      }
    }
    for (const p of liveProcs) {
      if (p && !p.killed) { try { p.kill(); } catch (_) {} }
    }
  });
  // Jaring pengaman terakhir: hentikan paksa sisa server lokal sebelum proses keluar.
  app.on("will-quit", (e) => {
    if (quitDone) return;
    const sisa = [...liveProcs].filter((p) => p && p.exitCode === null && p.signalCode === null);
    if (!sisa.length) return;
    e.preventDefault();
    quitDone = true;
    (async () => {
      for (const p of sisa) {
        try { p.kill("SIGKILL"); } catch (_) {}
      }
      await new Promise((r) => setTimeout(r, 300));
      for (const p of [...liveProcs]) {
        try { p.kill("SIGKILL"); } catch (_) {}
      }
      app.quit();
    })();
  });
}
