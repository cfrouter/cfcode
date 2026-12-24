// Preload aman (contextIsolation + sandbox): hanya membuka folder workspace
// lewat IPC ke main process. Tidak ada akses Node langsung ke renderer.
const { contextBridge, ipcRenderer } = require("electron");

contextBridge.exposeInMainWorld("cfcodeDesktop", {
  openWorkspace: () => ipcRenderer.invoke("cfcode:open-workspace"),
  showWorkspace: () => ipcRenderer.invoke("cfcode:show-workspace"),
  updates: {
    status: () => ipcRenderer.invoke("cfcode:update-status"),
    check: () => ipcRenderer.invoke("cfcode:update-check"),
    download: () => ipcRenderer.invoke("cfcode:update-download"),
    install: () => ipcRenderer.invoke("cfcode:update-install"),
    onStatus: (cb) => {
      const h = (_e, st) => {
        try { cb(st); } catch (_) {}
      };
      ipcRenderer.on("cfcode:update-status", h);
      return () => ipcRenderer.removeListener("cfcode:update-status", h);
    },
  },
});
