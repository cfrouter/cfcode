const $ = (s) => document.querySelector(s);
const $$ = (s) => Array.from(document.querySelectorAll(s));

const els = {
  thread: $('#thread'), chat: $('#chat'), empty: $('#empty'),
  center: $('#center'), app: $('#app'), sessionTitle: $('#sessionTitle'),
  input: $('#input'), send: $('#send'),
  modelBtn: $('#modelBtn'), modelName: $('#modelName'), modelPop: $('#modelPop'),
  modelSearch: $('#modelSearch'), modelList: $('#modelList'),
  ctxMeter: $('#ctxMeter'), ctxMeterSettings: $('#ctxMeterSettings'), planPill: $('#planPill'),
  modePill: $('#modePill'), goalPill: $('#goalPill'), mentionPop: $('#mentionPop'),
  activityPill: $('#activityPill'), usagePill: $('#usagePill'), dockDialog: $('#dockDialog'),
  ultraPill: $('#ultraPill'), undoPill: $('#undoPill'), attachRow: $('#attachRow'), imageInput: $('#imageInput'),
  sessions: $('#sessions'), sessionSearch: $('#sessionSearch'), wsName: $('#wsName'),
  projectRow: $('#projectRow'), projectName: $('#projectName'), wsRegion: $('#wsRegion'), searchToggle: $('#searchToggle'),
  sidebar: $('#sidebar'), burger: $('#burger'), collapseSidebar: $('#collapseSidebar'),
  plusBtn: $('#plusBtn'), plusPop: $('#plusPop'),
  settings: $('#settings'), scrim: $('#scrim'), toast: $('#toast'),
  rpanel: $('#rpanel'), panelBtn: $('#panelBtn'), rpClose: $('#rpClose'),
  rpFiles: $('#rpFiles'), rpOutput: $('#rpOutput'), rpGit: $('#rpGit'), rpPath: $('#rpPath'),
  rpList: $('#rpList'), rpPreview: $('#rpPreview'),
  pageView: $('#pageView'), pageTitle: $('#pageTitle'), pageSub: $('#pageSub'),
  pageActions: $('#pageActions'), pageBody: $('#pageBody'),
  autoBtn: $('#autoBtn'), connectorBtn: $('#connectorBtn'), moreBtn: $('#moreBtn'), morePop: $('#morePop'), pageBack: $('#pageBack'),
};

const state = {
  config: {}, models: [], sessions: [], busy: false, current: null, keyToastShown: false, planMode: false,
  goal: null, goalTimer: null, goalTimer2: null, pendingShell: null, msgQueue: [], mention: { items: [], index: 0, start: -1 },
  attachments: [], ultracode: false,
  authToastShown: false,
  aborting: false,
  activeSession: null, rpPath: '', rpTab: 'files', sbCollapsed: false, wsCollapsed: false,
  page: null, autoTab: 'enabled', automations: [], autoDraft: null,
  automationsError: '', contextGeneration: 0, contextDetailsFresh: true,
  live: { turns: 0, steps: 0, stepStart: 0, stepMs: 0, tokens: 0, prompt: 0, completion: 0, total: 0,
    cacheRead: 0, cacheWrite: 0, llmMs: 0, toolMs: 0, ttftMs: 0, ttftSteps: 0, decodeMs: 0, decodeTokens: 0,
    usage: null, ctx: null },
  busyFromServer: false,
  busyPoll: null,
  backends: [], selected: new Set(), plugins: [], pluginCommands: [], pluginCommandMap: {},
  connectors: null, connectorServers: [],
};

function toast(msg, ms = 2200) {
  els.toast.textContent = msg;
  els.toast.classList.remove('hidden');
  clearTimeout(toast._t);
  toast._t = setTimeout(() => els.toast.classList.add('hidden'), ms);
}

function esc(s) {
  return String(s).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;').replace(/'/g, '&#39;');
}

function fmtSize(n) {
  if (n < 1024) return n + ' B';
  if (n < 1048576) return (n / 1024).toFixed(1) + ' KB';
  return (n / 1048576).toFixed(1) + ' MB';
}

// Path helper lintas OS (Windows memakai \, Unix /).
function joinPath(a, b) {
  if (!a) return b;
  const sep = a.includes('\\') && !a.includes('/') ? '\\' : '/';
  return a.replace(/[\\/]+$/, '') + sep + b;
}
function parentPath(p) {
  const clean = String(p || '').replace(/[\\/]+$/, '');
  const i = Math.max(clean.lastIndexOf('/'), clean.lastIndexOf('\\'));
  return i > 0 ? clean.slice(0, i) : '';
}

/* ---------- markdown ---------- */
function md(src) {
  const blocks = [];
  let s = String(src).replace(/\u0000/g, '');
  s = esc(s);
  s = s.replace(/```([\w+-]*)\n?([\s\S]*?)```/g, (_, lang, code) => {
    const id = blocks.length;
    blocks.push(`<div class="code"><div class="code-head"><span>${esc(lang || 'code')}</span><button class="code-copy" data-copy="${id}">Salin</button></div><pre><code>${code.replace(/\n$/, '')}</code></pre></div>`);
    return `\u0000B${id}\u0000`;
  });
  const inline = (t) => {
    // Lindungi isi `code span` dari pemformatan bold/em/link.
    const spans = [];
    let x = t.replace(/`([^`\n]+)`/g, (_, c) => { spans.push(c); return '\u0000C' + (spans.length - 1) + '\u0000'; });
    x = x
      .replace(/\*\*([^*\n]+)\*\*/g, '<strong>$1</strong>')
      .replace(/(^|[^*])\*([^*\n]+)\*/g, '$1<em>$2</em>')
      .replace(/\[([^\]]+)\]\((https?:[^)\s]+)\)/g, '<a href="$2" target="_blank" rel="noreferrer">$1</a>');
    return x.replace(/\u0000C(\d+)\u0000/g, (_, i) => '<code>' + (spans[+i] ?? '') + '</code>');
  };
  const out = [];
  let list = null;
  const closeList = () => { if (list) { out.push(`</${list}>`); list = null; } };
  const lines = s.split('\n');
  const isRow = (l) => /^\s*\|/.test(l);
  const isSep = (l) => /^\s*\|?[ :|-]*-{2,}[ :|-]*\|?\s*$/.test(l);
  const cells = (r) => {
    const t = r.trim().replace(/^\|/, '').replace(/\|\s*$/, '');
    const parts = [];
    let cur = '';
    let inCode = false;
    for (const ch of t) {
      if (ch === '`') { inCode = !inCode; cur += ch; continue; }
      if (ch === '|' && !inCode) { parts.push(cur); cur = ''; continue; }
      cur += ch;
    }
    parts.push(cur);
    return parts.map((c) => inline(c.trim()));
  };
  for (let li = 0; li < lines.length; li++) {
    const line = lines[li];
    if (line.includes('\u0000B')) {
      closeList();
      for (const part of line.split(/(\u0000B\d+\u0000)/)) {
        if (/^\u0000B\d+\u0000$/.test(part)) out.push(part);
        else if (part.trim()) out.push(`<p>${inline(part.trim())}</p>`);
      }
      continue;
    }
    if (/^\s*$/.test(line)) { closeList(); continue; }
    // Tabel Markdown: | a | b | + baris pemisah | --- | --- |
    if (isRow(line) && li + 1 < lines.length && isSep(lines[li + 1])) {
      closeList();
      const head = cells(line);
      let lj = li + 2;
      const rows = [];
      while (lj < lines.length && isRow(lines[lj])) { rows.push(cells(lines[lj])); lj++; }
      const th = head.map((c) => `<th>${c}</th>`).join('');
      const tr = rows.map((r) => `<tr>${r.map((c) => `<td>${c}</td>`).join('')}</tr>`).join('');
      out.push(`<table><thead><tr>${th}</tr></thead><tbody>${tr}</tbody></table>`);
      li = lj - 1;
      continue;
    }
    let m;
    if ((m = line.match(/^(#{1,3})\s+(.*)$/))) { closeList(); out.push(`<h${m[1].length}>${inline(m[2])}</h${m[1].length}>`); continue; }
    if (/^\s*[-*]\s+/.test(line)) {
      if (list !== 'ul') { closeList(); out.push('<ul>'); list = 'ul'; }
      out.push(`<li>${inline(line.replace(/^\s*[-*]\s+/, ''))}</li>`);
      continue;
    }
    if (/^\s*\d+\.\s+/.test(line)) {
      if (list !== 'ol') { closeList(); out.push('<ol>'); list = 'ol'; }
      out.push(`<li>${inline(line.replace(/^\s*\d+\.\s+/, ''))}</li>`);
      continue;
    }
    if (/^&gt;\s?/.test(line)) { closeList(); out.push(`<blockquote>${inline(line.replace(/^&gt;\s?/, ''))}</blockquote>`); continue; }
    if (/^\s*---+\s*$/.test(line)) { closeList(); out.push('<hr>'); continue; }
    closeList();
    out.push(`<p>${inline(line)}</p>`);
  }
  closeList();
  return out.join('').replace(/\u0000B(\d+)\u0000/g, (_, i) => blocks[+i] || '');
}

/* ---------- thread rendering ---------- */
function showEmpty(show) {
  els.center.classList.toggle('empty-mode', show);
  if (els.empty) els.empty.classList.toggle('hidden', !show);
}
function scrollBottom() { els.chat.scrollTop = els.chat.scrollHeight; }

function addUser(text, images) {
  showEmpty(false);
  const el = document.createElement('div');
  el.className = 'msg user';
  const b = document.createElement('div');
  b.className = 'bubble';
  b.textContent = text;
  if (images && images.length) {
    const imgs = document.createElement('div');
    imgs.className = 'msg-images';
    for (const im of images) {
      const img = document.createElement('img');
      img.alt = im.name || im.path || 'gambar';
      img.src = '/api/upload/file?path=' + encodeURIComponent(im.path || '');
      imgs.appendChild(img);
    }
    b.appendChild(imgs);
  }
  el.appendChild(b);
  els.thread.appendChild(el);
  scrollBottom();
}

function addAssistant() {
  showEmpty(false);
  const el = document.createElement('div');
  el.className = 'msg assistant';
  el.innerHTML = `<div class="avatar">c</div><div class="bubble"><div class="md"></div></div>`;
  els.thread.appendChild(el);
  scrollBottom();
  const mdEl = el.querySelector('.md');
  return { el, bubble: el.querySelector('.bubble'), mdEl, raw: '', seg: { el: mdEl, raw: '' }, lastTool: null, toolCount: 0, running: null, stepStart: 0 };
}

/* ---------- segmen teks berurutan (kronologis) ---------- */
// Satu bubble assistant bisa berisi beberapa segmen teks yang diselingi tool card,
// approval, peringatan, atau blok sub. Setiap segmen punya elemen .md sendiri agar
// urutannya sesuai kronologi: teks → tool → teks → dst.
function ensureTextSegment(ctx) {
  if (!ctx.seg) {
    const el = document.createElement('div');
    el.className = 'md';
    ctx.bubble.appendChild(el);
    ctx.seg = { el, raw: '' };
    // Indikator proses harus tetap di baris paling bawah bubble.
    if (ctx.running && ctx.running.parentNode === ctx.bubble) ctx.bubble.appendChild(ctx.running);
  }
  ctx.mdEl = ctx.seg.el;
  ctx.raw = ctx.seg.raw;
  return ctx.seg;
}
function closeTextSegment(ctx) {
  if (ctx.seg) {
    // Flush render tertunda supaya teks segmen ini tidak hilang saat ditutup
    // sebelum requestAnimationFrame sempat jalan (mis. teks lalu tool_start).
    if (ctx.seg.raw) ctx.seg.el.innerHTML = md(ctx.seg.raw);
    ctx.seg.el.classList.remove('cursor');
    ctx.seg = null;
    ctx.mdEl = null;
    ctx.raw = '';
    ctx.renderPending = false;
  }
}
function removeAllCursors(ctx) {
  if (ctx.seg) ctx.seg.el.classList.remove('cursor');
  ctx.bubble.querySelectorAll('.md.cursor').forEach((e) => e.classList.remove('cursor'));
}

/* ---------- status proses langsung ("Memproses permintaan 3.2s ···") ---------- */
const TOOL_ACTIVITY = {
  read_file: ['Membaca file', 'Selesai membaca file'], list_dir: ['Membaca daftar file', 'Selesai membaca daftar file'],
  grep: ['Mencari di kode', 'Selesai mencari di kode'], write_file: ['Menulis file', 'Selesai menulis file'],
  edit_file: ['Mengubah file', 'Selesai mengubah file'], run_command: ['Menjalankan perintah', 'Selesai menjalankan perintah'],
  fetch_url: ['Membuka halaman web', 'Selesai membuka halaman web'],
};
function toolLabel(name, done) {
  const m = TOOL_ACTIVITY[name];
  if (m) return done ? m[1] : m[0];
  return done ? 'Selesai memanggil tool' : 'Memanggil tool';
}
function fmtDur(ms) {
  const s = ms / 1000;
  if (s < 60) return (Math.round(s * 10) / 10) + 's';
  const w = Math.round(s);
  return Math.floor(w / 60) + 'm' + (w % 60) + 's';
}
function ensureRunning(ctx) {
  if (!ctx.running) {
    const d = document.createElement('div');
    d.className = 'running-status';
    d.innerHTML = `<span class="run-dot"></span><span class="run-text"></span>`;
    ctx.bubble.appendChild(d);
    ctx.running = d;
    ctx.runningText = d.querySelector('.run-text');
  }
  return ctx.running;
}
function setRunning(ctx, label) {
  ensureRunning(ctx);
  ctx.runningLabel = label || 'Memproses';
  // Indikator proses selalu di baris paling bawah bubble (di bawah tool card).
  ctx.bubble.appendChild(ctx.running);
  updateRunningText(ctx);
}
function updateRunningText(ctx) {
  if (!ctx.running) return;
  const since = ctx.stepStart || state.live.stepStart;
  const ms = since ? Math.max(0, Date.now() - since) : 0;
  ctx.runningText.textContent = `${ctx.runningLabel || 'Memproses'} ${fmtDur(ms)} ···`;
}
function finishRunning(ctx) {
  if (ctx.running) { ctx.running.remove(); ctx.running = null; ctx.runningText = null; }
}
setInterval(() => { if (state.current && state.current.running) updateRunningText(state.current); }, 500);

function addToolCard(ctx, name, args, backend, id) {
  const d = document.createElement('details');
  d.className = 'tool';
  d.innerHTML = `<summary><span class="t-chev">▶</span><span class="t-name"></span><span class="t-args"></span><span class="t-state">jalan…</span></summary><pre></pre>`;
  d.querySelector('.t-name').textContent = name;
  d.querySelector('.t-args').textContent = (args || '').replace(/\s+/g, ' ').slice(0, 140);
  ctx.bubble.appendChild(d);
  ctx.toolCount++;
  let parsedArgs = {};
  try { parsedArgs = typeof args === 'string' ? JSON.parse(args) : (args || {}); } catch (_) {}
  const card = { el: d, state: d.querySelector('.t-state'), pre: d.querySelector('pre'), name, backend: backend || '', args: parsedArgs, id: id || '' };
  ctx.lastTool = card;
  ctx.toolsByBackend = ctx.toolsByBackend || {};
  ctx.toolsByBackend[card.backend] = card;
  if (card.id) {
    ctx.toolsById = ctx.toolsById || {};
    ctx.toolsById[card.id] = card;
  }
  scrollBottom();
  return card;
}

function addSubBlock(ctx, name) {
  closeTextSegment(ctx);
  const el = document.createElement('div');
  el.className = 'sub-block';
  el.innerHTML = `<div class="sub-head"><b></b><span class="st">jalan…</span></div><div class="md cursor"></div>`;
  el.querySelector('b').textContent = name;
  ctx.bubble.appendChild(el);
  scrollBottom();
  return { el, st: el.querySelector('.st'), mdEl: el.querySelector('.md'), raw: '' };
}

// Notifikasi desktop (hanya saat jendela tidak fokus); di Electron izin
// `notifications` sudah diizinkan main process.
function notifyDesktop(title, body) {
  try {
    if (typeof Notification === 'undefined' || Notification.permission !== 'granted') return;
    if (!document.hidden && document.hasFocus()) return;
    const n = new Notification(title, { body: body || '' });
    n.onclick = () => { try { window.focus(); n.close(); } catch (_) {} };
  } catch (_) {}
}

function showApproval(ctx, ev) {
  const card = document.createElement('div');
  card.className = 'approval';
  card.dataset.approvalId = ev.id;
  card.innerHTML = `<h4>Izinkan tool <code></code>?</h4><pre></pre><div class="row">
      <button class="btn primary" data-a="allow">Izinkan</button>
      <button class="btn ghost" data-a="deny">Tolak</button>
      <button class="btn ghost" data-a="always">Selalu izinkan</button>
    </div>`;
  card.querySelector('code').textContent = ev.name;
  card.querySelector('pre').textContent = ev.args || '';
  // Pratinjau diff (write_file/edit_file) sebelum user memberi izin.
  if (ev.diff) {
    const diff = document.createElement('pre');
    diff.className = 'diff';
    const diffLines = String(ev.diff).split('\n');
    if (diffLines.length && diffLines[diffLines.length - 1] === '') diffLines.pop();
    diffLines.forEach((line) => {
      const row = document.createElement('span');
      const plus = line.startsWith('+') && !line.startsWith('+++');
      const minus = line.startsWith('-') && !line.startsWith('---');
      row.className = plus ? 'd-add' : minus ? 'd-del' : line.startsWith('@@') ? 'd-hunk' : 'd-ctx';
      row.textContent = line + '\n';
      diff.appendChild(row);
    });
    card.querySelector('pre').insertAdjacentElement('afterend', diff);
  }
  notifyDesktop('cfcode butuh persetujuan', 'Tool ' + ev.name + ' menunggu izin Anda');
  const row = card.querySelector('.row');
  ctx.bubble.appendChild(card);
  setRunning(ctx, 'Menunggu persetujuan Anda');
  row.addEventListener('click', async (e) => {
    const btn = e.target.closest('button[data-a]');
    if (!btn) return;
    const a = btn.dataset.a;
    if (a === 'always' && !confirm('Izinkan SEMUA tool berikutnya tanpa konfirmasi selama sesi ini?')) return;
    const buttons = Array.from(row.querySelectorAll('button'));
    buttons.forEach((b) => { b.disabled = true; });
    let ok = false;
    try {
      const r = await fetch('/api/approve', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ id: ev.id, allow: a !== 'deny', always: a === 'always' }),
      });
      ok = r.ok;
      if (!ok) toast('Persetujuan kedaluwarsa atau gagal dikirim');
    } catch (_) {
      toast('Gagal mengirim persetujuan');
    }
    if (ok) {
      row.outerHTML = `<div class="answered">${a === 'deny' ? 'Ditolak.' : a === 'always' ? 'Diizinkan, dan semua tool berikutnya berjalan otomatis.' : 'Diizinkan.'}</div>`;
    } else {
      buttons.forEach((b) => { b.disabled = false; });
    }
  });
  scrollBottom();
}

/* ---------- send / stream ---------- */
function scheduleRender(ctx) {
  if (ctx.renderPending) return;
  ctx.renderPending = true;
  requestAnimationFrame(() => {
    ctx.renderPending = false;
    if (!ctx.seg) return;
    ctx.seg.el.innerHTML = md(ctx.seg.raw);
    scrollBottom();
  });
}

// Hentikan turn yang sedang berjalan (kalau ada) lalu tunggu sampai server idle.
// Dipakai tombol Sesi baru / buka sesi / hapus sesi supaya tidak lagi mentok
// "Tunggu permintaan selesai".
async function abortAndWaitIdle(timeoutMs = 20000) {
  const deadline = Date.now() + timeoutMs;
  try {
    await fetch('/api/abort', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: '{}' });
  } catch (_) {}
  // Tunggu stream lokal selesai (finally di send()).
  while (Date.now() < deadline && state.busy) {
    await new Promise((r) => setTimeout(r, 100));
  }
  // Pastikan server juga sudah tidak busy (kalau busy berasal dari sesi lain).
  while (Date.now() < deadline) {
    try {
      const r = await fetch('/api/config');
      if (r.ok) {
        const c = await r.json();
        if (!c.busy) break;
      }
    } catch (_) {}
    await new Promise((r) => setTimeout(r, 200));
  }
  state.busy = false;
  state.aborting = false;
  if (els.send) { els.send.classList.remove('stop'); els.send.title = ''; }
}

const PROMPTS_KEY = 'cfcode-prompts-v1';
function loadPrompts() {
  try {
    const j = JSON.parse(localStorage.getItem(PROMPTS_KEY) || '{}');
    return j && typeof j === 'object' && !Array.isArray(j) ? j : {};
  } catch (_) { return {}; }
}
function savePrompts(p) {
  try { localStorage.setItem(PROMPTS_KEY, JSON.stringify(p)); } catch (_) {}
}
function addSlashNote(text) {
  showEmpty(false);
  const d = document.createElement('div');
  d.className = 'slash-note';
  d.textContent = text;
  els.thread.appendChild(d);
  scrollBottom();
}
// Perintah bawaan Web UI: /help /new /compact /context /export /prompt /simpan.
// Mengembalikan true bila perintah ditangani (tidak dikirim ke model).
async function handleSlashCommand(raw) {
  const m = raw.match(/^\/([a-zA-Z0-9_-]+)(?:\s+([\s\S]*))?$/);
  if (!m) return false;
  const cmd = m[1].toLowerCase();
  const arg = (m[2] || '').trim();
  switch (cmd) {
    case 'help': {
      const list = ['/new — sesi baru', '/compact — ringkas konteks percakapan', '/context — status konteks',
        '/export — unduh sesi ini (.md)', '/prompt [nama] — daftar / pakai prompt tersimpan',
        '/simpan <nama> <isi> — simpan prompt', '/model <id> — ganti model',
        '/init — buat AGENTS.md untuk proyek ini', '/status — status sesi & mode',
        '/goal <objektif> — agent bekerja otomatis sampai selesai (/goal off = stop)',
        '/hotkeys — daftar pintasan keyboard',
        '/undo — pulihkan percakapan (dan file) ke sebelum pesan terakhir',
        '/checkpoints — daftar checkpoint sesi',
        '/restore <id> — pulihkan ke checkpoint tertentu',
        '/ultracode on|off|status — orkestrasi multi-agent (subagent paralel)',
        'lampir gambar: tombol + (Lampirkan gambar), tempel (Ctrl+V), atau seret file',
        '!perintah — jalankan shell, output dilampirkan ke pesan berikutnya',
        '@nama-file — referensi file proyek (ada saran otomatis)', '/help — daftar ini'];
      if (state.pluginCommands.length) list.push('Plugin: ' + state.pluginCommands.map((n) => '/' + n).join(' · '));
      addSlashNote('Perintah:\n' + list.join('\n'));
      return true;
    }
    case 'new': case 'clear': case 'reset':
      $('#newChat').click();
      return true;
    case 'compact': {
      if (state.busy) { toast('Masih ada permintaan berjalan — tunggu selesai'); return true; }
      try {
        const r = await fetch('/api/compact', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: '{}' });
        const j = await r.json().catch(() => ({}));
        if (!r.ok) throw new Error(j.error || ('HTTP ' + r.status));
        if (j.compacted) toast('Konteks diringkas: ' + j.before + ' → ' + j.messages + ' pesan · ' + fmtTokens(j.tokens_before) + ' → ' + fmtTokens(j.tokens) + ' token');
        else toast('Belum ada yang bisa diringkas');
        await loadConfig();
      } catch (e) { toast('Compaction gagal: ' + (e.message || e)); }
      return true;
    }
    case 'context': {
      const c = state.live.ctx || {};
      const lim = c.limit || 0;
      const tok = c.tokens || 0;
      const pct = lim ? Math.round(tok * 100 / lim) : 0;
      toast('Konteks: ~' + fmtExact(tok) + ' / ' + fmtExact(lim) + ' token (' + pct + '%) · ' + (c.messages || 0) + ' pesan');
      return true;
    }
    case 'export':
      if (!state.activeSession) { toast('Belum ada sesi untuk diekspor'); return true; }
      exportSession({ name: state.activeSession });
      return true;
    case 'prompt': {
      const prompts = loadPrompts();
      const names = Object.keys(prompts);
      if (!arg) {
        addSlashNote(names.length ? 'Prompt tersimpan:\n' + names.map((n) => '/prompt ' + n).join('\n') : 'Belum ada prompt tersimpan. Pakai: /simpan <nama> <isi>');
        return true;
      }
      if (!Object.prototype.hasOwnProperty.call(prompts, arg)) { toast('Prompt tidak ditemukan: ' + arg); return true; }
      els.input.value = String(prompts[arg] || '');
      autoGrow();
      els.input.focus();
      toast('Prompt "' + arg + '" dimuat — tekan Enter untuk mengirim');
      return true;
    }
    case 'init': {
      if (state.busy) { toast('Masih ada permintaan berjalan — tunggu selesai'); return true; }
      send('Analisis proyek di workspace ini (baca README, manifest dependensi, dan beberapa file kunci). Lalu tulis file AGENTS.md di root workspace berisi panduan singkat untuk agent berikutnya: ringkasan proyek, cara build & test, konvensi kode, dan hal yang harus dihindari. Gunakan write_file untuk menulis AGENTS.md.');
      return true;
    }
    case 'status': {
      const c = state.config || {};
      const lines = [
        'model: ' + (c.model || '-'),
        'versi: ' + (c.version || '-'),
        'workspace: ' + (c.workspace || '-'),
        'mode izin: ' + ({ penuh: 'Full Access', otomatis: 'Approve for Me', tanya: 'Ask' }[permModeOf(c)] || permModeOf(c)),
        'mode rencana: ' + (state.planMode ? 'aktif' : 'nonaktif'),
        'ultracode: ' + (state.ultracode ? 'aktif' : 'nonaktif'),
        'konteks: ~' + fmtExact((state.live.ctx && state.live.ctx.tokens) || 0) + ' / ' + fmtExact((state.live.ctx && state.live.ctx.limit) || 0),
        'goal: ' + (state.goal ? state.goal.text : '-'),
      ];
      addSlashNote(lines.join('\n'));
      return true;
    }
    case 'goal': {
      if (!arg || /^(off|stop|batal|selesai)$/i.test(arg)) { stopGoal(); return true; }
      if (state.busy) { toast('Masih ada permintaan berjalan — tunggu selesai sebelum memulai goal'); return true; }
      addSlashNote('Goal: ' + arg);
      startGoal(arg);
      send('[GOAL] ' + arg + '\n\nKerjakan goal ini sampai tuntas langkah demi langkah. Jika goal sudah selesai, tulis GOAL SELESAI di akhir jawaban.');
      return true;
    }
    case 'undo': {
      if (state.busy) { toast('Masih ada permintaan berjalan — tunggu selesai'); return true; }
      const r = await fetch('/api/checkpoints');
      const j = await r.json().catch(() => ({}));
      const list = j.checkpoints || [];
      if (!list.length) { toast('Belum ada checkpoint untuk sesi ini'); return true; }
      const last = list[list.length - 1];
      const restoreFiles = !!(last.files && last.files.length) && confirm('Pulihkan juga ' + last.files.length + ' file ke kondisi sebelum turn ini?');
      await restoreCheckpoint(last.id, restoreFiles);
      return true;
    }
    case 'checkpoints': {
      const r = await fetch('/api/checkpoints');
      const j = await r.json().catch(() => ({}));
      const list = j.checkpoints || [];
      if (!list.length) { addSlashNote('Belum ada checkpoint.'); return true; }
      addSlashNote('Checkpoint (terlama → terbaru):\n' + list.map((c, i) => (i + 1) + '. ' + c.id + ' · ' + (c.label || '-') + (c.files && c.files.length ? ' · ' + c.files.length + ' file' : '')).join('\n') + '\n\nPakai /restore <id> untuk memulihkan.');
      return true;
    }
    case 'restore': {
      if (!arg) { toast('Format: /restore <id>'); return true; }
      await restoreCheckpoint(arg, false);
      return true;
    }
    case 'ultracode': case 'ultraloop': {
      const sub = (arg || '').toLowerCase();
      if (sub === 'on' || sub === '1') {
        const r = await fetch('/api/ultracode', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ enabled: true }) });
        state.ultracode = !!(await r.json().catch(() => ({}))).enabled;
        renderUltraPill();
        addSlashNote('Ultracode aktif — agent boleh memakai subagent paralel (scout/planner/worker/reviewer).');
        return true;
      }
      if (sub === 'off' || sub === '0') {
        const r = await fetch('/api/ultracode', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ enabled: false }) });
        state.ultracode = !!(await r.json().catch(() => ({}))).enabled;
        renderUltraPill();
        addSlashNote('Ultracode nonaktif.');
        return true;
      }
      addSlashNote('Ultracode: ' + (state.ultracode ? 'aktif' : 'nonaktif') + '\nPerintah: /ultracode on | off | status | help\n\nSaat aktif, agent boleh memakai tool subagent (scout/planner/worker/reviewer) dan memecah tugas paralel. Isi tool subagent terlihat di thread sebagai blok subagent:<jenis>.');
      return true;
    }
    case 'hotkeys': {
      addSlashNote([
        'Enter — kirim pesan',
        'Shift+Enter — baris baru',
        'Shift+Tab — putar mode izin (Ask / Approve for Me / Full Access)',
        'Ctrl+K — sesi baru',
        '@file — referensi file (saran otomatis)',
        '!perintah — jalankan shell lalu lampirkan output',
        '/ — perintah bawaan (/help untuk daftar)',
      ].join('\n'));
      return true;
    }
    case 'simpan': case 'save': {
      const pm = arg.match(/^([a-zA-Z0-9_-]{1,32})\s+([\s\S]+)$/);
      if (!pm) { toast('Format: /simpan <nama> <isi prompt>'); return true; }
      const prompts = loadPrompts();
      prompts[pm[1]] = pm[2].trim();
      savePrompts(prompts);
      toast('Prompt "' + pm[1] + '" disimpan');
      return true;
    }
  }
  return false;
}

/* ---------- Step-Code style: !cmd, @file, /goal, mode izin ---------- */
function permModeOf(cfg) {
  if (cfg && cfg.full_access) return 'penuh';
  if (cfg && (cfg.auto_approve || cfg.approve_always)) return 'otomatis';
  return 'tanya';
}
async function setPermissionMode(mode) {
  try {
    const r = await fetch('/api/permission-mode', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ mode }) });
    const j = await r.json().catch(() => ({}));
    if (!r.ok) throw new Error(j.error || ('HTTP ' + r.status));
    await loadConfig();
    renderPermPill();
    return true;
  } catch (e) { toast('Gagal mengubah mode izin: ' + (e.message || e)); return false; }
}
function renderPermPill() {
  if (!els.modePill) return;
  const m = permModeOf(state.config);
  els.modePill.textContent = m === 'penuh' ? 'Full Access' : m === 'otomatis' ? 'Approve for Me' : 'Ask';
  els.modePill.classList.toggle('active', m !== 'tanya');
}
async function cyclePermMode() {
  const cur = permModeOf(state.config);
  const nextMode = cur === 'tanya' ? 'approve' : cur === 'otomatis' ? 'full' : 'ask';
  if (!(await setPermissionMode(nextMode))) return;
  toast('Mode izin: ' + (nextMode === 'full' ? 'Full Access (akses penuh + auto-approve)' : nextMode === 'approve' ? 'Approve for Me (auto-approve)' : 'Ask (konfirmasi tiap aksi)'));
}

async function runShellShortcut(raw) {
  const cmd = String(raw || '').replace(/^!/, '').trim();
  if (!cmd) { toast('Format: !perintah'); return; }
  if (state.busy) { toast('Masih ada permintaan berjalan — tunggu selesai'); return; }
  showEmpty(false);
  addUser('!' + cmd);
  let out = '';
  let ok = false;
  try {
    let r = await fetch('/api/shell', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ command: cmd }) });
    let j = await r.json().catch(() => ({}));
    if (!r.ok && j && j.need_confirm) {
      if (!confirm('Perintah terdeteksi berisiko:\n\n' + cmd + '\n\nTetap jalankan?')) { toast('Dibatalkan'); return; }
      r = await fetch('/api/shell', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ command: cmd, confirm: true }) });
      j = await r.json().catch(() => ({}));
    }
    if (!r.ok) throw new Error(j.error || ('HTTP ' + r.status));
    out = String(j.output || '');
    ok = !!j.ok;
  } catch (e) { out = 'Gagal menjalankan: ' + (e.message || e); }
  const pre = document.createElement('pre');
  pre.className = 'shell-note' + (ok ? '' : ' err');
  pre.textContent = '$ ' + cmd + '\n' + (out || '(tanpa output)');
  els.thread.appendChild(pre);
  scrollBottom();
  state.pendingShell = { command: cmd, output: out };
  if (!ok) toast('Perintah gagal — output tetap dilampirkan ke pesan berikutnya');
}

async function expandContextForSend(text) {
  let apiText = text;
  if (state.pendingShell) {
    const sh = state.pendingShell;
    state.pendingShell = null;
    const out = sh.output.length > 40000 ? sh.output.slice(0, 40000) + '\n… (dipotong)' : sh.output;
    apiText = 'Hasil perintah shell `!' + sh.command + '`:\n```\n' + out + '\n```\n\n' + apiText;
  }
  const refs = [];
  const re = /(^|\s)@([^\s@]+)/g;
  let m;
  while ((m = re.exec(text)) && refs.length < 3) {
    const p = m[2].replace(/[.,;:)\]]+$/, '');
    if (p && !refs.includes(p)) refs.push(p);
  }
  let prefix = '';
  for (const p of refs) {
    try {
      const r = await fetch('/api/file?path=' + encodeURIComponent(p));
      const j = await r.json().catch(() => ({}));
      if (!r.ok) continue;
      let c = String(j.content || '');
      if (c.length > 12000) c = c.slice(0, 12000) + '\n… (dipotong)';
      prefix += 'Referensi file @' + p + ':\n```\n' + c + '\n```\n\n';
    } catch (_) {}
  }
  return prefix + apiText;
}

/* ---------- @file autocomplete ---------- */
function hideMention() {
  if (els.mentionPop) els.mentionPop.classList.add('hidden');
  state.mention = { items: [], index: 0, start: -1 };
}
function renderMention() {
  if (!els.mentionPop) return;
  const mm = state.mention;
  els.mentionPop.innerHTML = '';
  mm.items.forEach((p, i) => {
    const b = document.createElement('button');
    b.type = 'button';
    b.className = 'mention-item' + (i === mm.index ? ' active' : '');
    b.textContent = p;
    b.onmousedown = (e) => { e.preventDefault(); pickMention(p); };
    els.mentionPop.appendChild(b);
  });
  els.mentionPop.classList.toggle('hidden', !mm.items.length);
}
let mentionTimer = null;
function checkMention() {
  const el = els.input;
  const pos = el.selectionStart || 0;
  const before = el.value.slice(0, pos);
  const m = before.match(/(^|\s)@([^\s@]*)$/);
  if (!m) { hideMention(); return; }
  const q = m[2].replace(/[.,;:)\]]+$/, '');
  const start = pos - (m[2].length) - 1;
  clearTimeout(mentionTimer);
  mentionTimer = setTimeout(async () => {
    try {
      const r = await fetch('/api/files/index?q=' + encodeURIComponent(q));
      const j = await r.json().catch(() => ({}));
      if (!r.ok) return;
      state.mention = { items: (j.files || []).slice(0, 8), index: 0, start };
      renderMention();
    } catch (_) {}
  }, 140);
}
function pickMention(p) {
  const el = els.input;
  const pos = el.selectionStart || 0;
  const start = state.mention.start >= 0 ? state.mention.start : pos;
  el.value = el.value.slice(0, start) + '@' + p + ' ' + el.value.slice(pos);
  const caret = start + p.length + 2;
  el.setSelectionRange(caret, caret);
  hideMention();
  autoGrow();
  el.focus();
}

/* ---------- /goal: objektif berjalan otomatis ---------- */
function goalDone(text) {
  const lines = String(text || '').split('\n')
    .map((x) => x.trim().replace(/^[>\-*_`\s]+|[`*_]+$/g, '').trim())
    .filter(Boolean);
  return lines.slice(-4).some((l) => /^goal\s*selesai[.!]?$/i.test(l));
}
function renderGoalPill() {
  if (!els.goalPill) return;
  if (!state.goal) { els.goalPill.classList.add('hidden'); return; }
  const secs = Math.max(0, Math.floor((Date.now() - state.goal.startedAt) / 1000));
  const mm = String(Math.floor(secs / 60)).padStart(2, '0');
  const ss = String(secs % 60).padStart(2, '0');
  els.goalPill.textContent = 'Goal ' + mm + ':' + ss + ' · putaran ' + state.goal.turns;
  els.goalPill.classList.remove('hidden');
  els.goalPill.classList.add('active');
  els.goalPill.title = 'Goal aktif: ' + state.goal.text.slice(0, 120) + ' — klik untuk berhenti';
}
function startGoal(text) {
  stopGoal(true);
  state.goal = { text, startedAt: Date.now(), turns: 1 };
  renderGoalPill();
  state.goalTimer = setInterval(renderGoalPill, 1000);
  toast('Goal aktif — agent bekerja otomatis sampai menulis GOAL SELESAI');
}
function stopGoal(silent) {
  if (state.goalTimer) { clearInterval(state.goalTimer); state.goalTimer = null; }
  if (state.goalTimer2) { clearTimeout(state.goalTimer2); state.goalTimer2 = null; }
  const had = !!state.goal;
  state.goal = null;
  renderGoalPill();
  if (had && !silent) toast('Goal dihentikan');
}
function maybeContinueGoal(ctx) {
  if (!state.goal) return;
  const txt = (ctx && ctx.bubble ? ctx.bubble.innerText : '') || '';
  const failed = ctx && ctx.bubble && ctx.bubble.querySelector('.err-note');
  if (goalDone(txt)) { toast('Goal selesai'); stopGoal(true); return; }
  if (failed) { stopGoal(true); return; }
  if (state.goal.turns >= 12) { toast('Goal berhenti otomatis setelah 12 putaran'); stopGoal(true); return; }
  state.goal.turns += 1;
  renderGoalPill();
  state.goalTimer2 = setTimeout(() => {
    if (state.goal && !state.busy) send('Lanjutkan goal: ' + state.goal.text + '\n\nLanjutkan dari langkah terakhir. Jika goal sudah tuntas, tulis GOAL SELESAI di akhir jawaban.');
  }, 1200);
}

async function send(text) {
  text = (text || '').trim();
  const hasAttach = !!(state.attachments && state.attachments.length);
  if (!text && !hasAttach) return;
  if (text && text.startsWith('!')) { await runShellShortcut(text); return; }
  if (text && text.startsWith('/') && await handleSlashCommand(text)) return;
  if (state.busy) {
    if (hasAttach) { toast('Tunggu turn ini selesai sebelum mengirim gambar'); return; }
    state.msgQueue = state.msgQueue || [];
    if (state.msgQueue.length >= 20) { toast('Antrean penuh (20 pesan)'); return; }
    state.msgQueue.push(text);
    els.input.value = '';
    autoGrow();
    toast('Pesan masuk antrean (' + state.msgQueue.length + ') — dikirim setelah turn ini selesai');
    return;
  }
  // Minta izin notifikasi desktop sekali (butuh gesture user = pengiriman pesan).
  try {
    if (typeof Notification !== 'undefined' && Notification.permission === 'default') Notification.requestPermission().catch(() => {});
  } catch (_) {}
  const originalText = text;
  // Perintah dari plugin (mis. /review) -> prompt plugin.
  const slash = text.match(/^\/([a-zA-Z0-9_-]+)\s*([\s\S]*)$/);
  if (slash && state.pluginCommands.includes(slash[1])) {
    const pc = state.pluginCommandMap[slash[1]];
    text = (pc && pc.prompt ? pc.prompt : '') + (slash[2] ? '\n\nTambahan dari user: ' + slash[2] : '');
  }
  const mCmd = text.match(/^\/model\s+(.+)$/);
  if (mCmd) {
    els.input.value = '';
    autoGrow();
    const ok = await saveConfig({ model: mCmd[1].trim() });
    toast(ok ? 'Model → ' + mCmd[1].trim() : 'Gagal mengganti model');
    return;
  }
  const sendImages = (state.attachments || []).slice();
  state.busy = true;
  state.aborting = false;
  els.send.classList.add('stop');
  els.send.title = 'Berhenti';
  if (!els.thread.children.length) setTitle(originalText || '(gambar)');
  addUser(originalText, sendImages);
  els.input.value = '';
  autoGrow();
  state.attachments = [];
  renderAttachments();
  const ctx = addAssistant();
  state.current = ctx;
  ctx.stepStart = Date.now();
  resetLive();
  state.live.stepStart = ctx.stepStart;
  setRunning(ctx, 'Menganalisis permintaan');

  const apiText = await expandContextForSend(text);
  try {
    const res = await fetch('/api/chat', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ text: apiText, backends: Array.from(state.selected), images: sendImages }),
    });
    if (!res.ok) {
      if (res.status === 409 && state.busyFromServer) {
        finishRunning(ctx);
        removeAllCursors(ctx);
        ctx.el.classList.add('request-rejected');
        toast('Permintaan lain masih berjalan di tab lain');
      } else {
        const j = await res.json().catch(() => ({}));
        throw new Error(j.error || ('HTTP ' + res.status));
      }
      return;
    }
    const reader = res.body.getReader();
    const dec = new TextDecoder();
    let buf = '';
    for (;;) {
      const { value, done } = await reader.read();
      if (done) break;
      buf += dec.decode(value, { stream: true });
      let idx;
      while ((idx = buf.indexOf('\n\n')) >= 0) {
        const chunk = buf.slice(0, idx);
        buf = buf.slice(idx + 2);
        if (!chunk.startsWith('data:')) continue;
        let ev;
        try { ev = JSON.parse(chunk.replace(/^data:\s*/, '')); } catch (_) { continue; }
        handleEvent(ctx, ev);
      }
    }
  } catch (e) {
    finishRunning(ctx);
    closeTextSegment(ctx);
    const d = document.createElement('div');
    d.className = 'err-note';
    d.textContent = 'Kesalahan: ' + e.message;
    ctx.bubble.appendChild(d);
  } finally {
    finishRunning(ctx);
    removeAllCursors(ctx);
    state.busy = false;
    state.aborting = false;
    els.send.classList.remove('stop');
    els.send.title = '';
    state.current = null;
    state.justFinishedAt = Date.now();
    {
      const doneText = ((ctx.mdEl && ctx.mdEl.textContent) || '').replace(/\s+/g, ' ').trim().slice(0, 140);
      notifyDesktop('cfcode selesai', doneText || 'Tugas selesai');
    }
    els.input.focus();
    loadConfig();
    loadSessions();
    if (state.rpTab === 'output') loadTerminals();
    maybeContinueGoal(ctx);
    if (state.msgQueue && state.msgQueue.length && !state.goal) {
      const next = state.msgQueue.shift();
      setTimeout(() => {
        if (state.busy || state.goal) return;
        // Simpan ketikan baru user supaya tidak ikut terhapus saat antrean dikirim.
        const typed = els.input.value;
        send(next);
        if (typed) { els.input.value = typed; autoGrow(); }
      }, 200);
    }
  }
}

async function abortTurn() {
  if (!state.busy || state.aborting) return;
  state.aborting = true;
  try {
    const r = await fetch('/api/abort', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: '{}' });
    if (!r.ok) { state.aborting = false; toast('Gagal mengirim permintaan berhenti'); return; }
    if (state.goal) stopGoal(true);
    toast('Menghentikan…');
  } catch (_) { state.aborting = false; toast('Gagal mengirim permintaan berhenti'); }
}

function handleEvent(ctx, ev) {
    if (ev.backend) {
      ctx.subs = ctx.subs || {};
      if (!ctx.subs[ev.backend]) ctx.subs[ev.backend] = addSubBlock(ctx, ev.backend);
      const sub = ctx.subs[ev.backend];
      if (ev.type === 'delta') { sub.raw += ev.text; sub.mdEl.innerHTML = md(sub.raw); scrollBottom(); return; }
      if (ev.type === 'sub_start') { sub.st.textContent = 'berjalan…'; setRunning(ctx, 'Menganalisis permintaan'); return; }
      if (sub.closed) return;
      if (ev.type === 'sub_end') {
        sub.closed = true;
        sub.st.textContent = ev.error ? 'gagal: ' + ev.error : `${ev.chars} karakter`;
        sub.mdEl.classList.remove('cursor');
        return;
      }
      if (ev.type === 'tool_start') { setRunning(ctx, toolLabel(ev.name, false)); sub.st.textContent = toolLabel(ev.name, false); return; }
      if (ev.type === 'tool_result') { sub.st.textContent = 'selesai'; return; }
      // Event lain dari subagent (usage/step/context/warn) tidak boleh bocor ke
      // state/pemutar utama — cukup ditangani blok sub di atas.
      return;
    }
  switch (ev.type) {
    case 'step_start':
      ctx.stepStart = Date.now();
      state.live.stepStart = ctx.stepStart;
      state.live.steps += 1;
      setRunning(ctx, 'Menganalisis permintaan');
      renderDock();
      break;
    case 'step_end':
      state.live.stepMs += ev.ms || 0;
      state.live.llmMs += ev.ms || 0;
      if (ev.turns && ev.turns > state.live.turns) state.live.turns = ev.turns;
      renderDock();
      break;
    case 'delta': {
      if (!ctx.seg) {
        const seg = ensureTextSegment(ctx);
        seg.el.classList.add('cursor');
      }
      ctx.seg.raw += ev.text;
      scheduleRender(ctx);
      break;
    }
    case 'tool_start':
      // Tutup segmen teks sebelum tool card supaya urutan tetap kronologis.
      closeTextSegment(ctx);
      addToolCard(ctx, ev.name, ev.args, ev.backend || '', ev.id || '');
      setRunning(ctx, toolLabel(ev.name, false));
      break;
    case 'tool_result': {
      const card = (ev.id && ctx.toolsById && ctx.toolsById[ev.id]) || (ev.backend && ctx.toolsByBackend && ctx.toolsByBackend[ev.backend]) || ctx.lastTool;
      if (card) {
        if (ev.args) { try { card.args = JSON.parse(ev.args); } catch (_) {} }
        card.pre.textContent += (card.pre.textContent ? '\n' : '') + (ev.output || '');
        card.el.classList.add('ok');
        card.state.textContent = 'selesai';
        const undoID = card.args && card.args._undo && card.args._undo.undo_id ? String(card.args._undo.undo_id) : '';
        if (undoID && (card.name === 'write_file' || card.name === 'edit_file')) {
          const action = document.createElement('button');
          action.className = 'btn ghost sm'; action.textContent = 'Undo perubahan';
          action.onclick = async () => {
            if (!confirm('Pulihkan file ini ke isi sebelum perubahan?\\n' + String(card.args.path || ''))) return;
            try {
              const r = await fetch('/api/file/undo', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ undo_id: undoID }) });
              const j = await r.json(); if (!r.ok) throw new Error(j.error || 'Undo gagal');
              action.disabled = true; action.textContent = 'Dipulihkan'; toast('File dipulihkan');
            } catch (e) { toast(e.message || 'Undo gagal'); }
          };
          card.el.appendChild(action);
        }
      }
      setRunning(ctx, 'Menganalisis permintaan'); scrollBottom(); break;
    }
    case 'tool_denied':
      {
        const dc = (ev.id && ctx.toolsById && ctx.toolsById[ev.id]) || ctx.lastTool;
        if (dc) { dc.el.classList.add('denied'); dc.state.textContent = 'ditolak'; }
      }
      break;
    case 'approval':
      closeTextSegment(ctx);
      showApproval(ctx, ev);
      break;
    case 'approval_expired': {
      const c = els.thread.querySelector(`.approval[data-approval-id="${ev.id}"]`);
      if (c) {
        const row = c.querySelector('.row');
        if (row) row.outerHTML = '<div class="answered">Kedaluwarsa (tidak dijawab).</div>';
      }
      break;
    }
    case 'warn': {
      closeTextSegment(ctx);
      const d = document.createElement('div');
      d.className = 'warn-note';
      d.textContent = 'Peringatan: ' + ev.message;
      ctx.bubble.appendChild(d);
      break;
    }
    case 'error': {
      closeTextSegment(ctx);
      const d = document.createElement('div');
      d.className = 'err-note';
      d.textContent = 'Kesalahan: ' + ev.message;
      ctx.bubble.appendChild(d);
      finishRunning(ctx);
      break;
    }
    case 'context':
      renderContext(ev, true);
      break;
    case 'usage': {
      const l = state.live;
      l.turns = ev.turns || l.turns;
      l.prompt = ev.prompt || 0; l.completion = ev.completion || 0; l.total = ev.total || 0;
      l.cacheRead = ev.cache_read || 0; l.cacheWrite = ev.cache_write || 0;
      l.llmMs = ev.llm_ms || l.llmMs; l.toolMs = ev.tool_ms || 0;
      l.ttftMs = ev.ttft_ms || 0; l.ttftSteps = ev.ttft_steps || 0;
      l.decodeMs = ev.decode_ms || 0; l.decodeTokens = ev.decode_tokens || 0;
      l.usage = ev;
      finishRunning(ctx);
      renderUsageNote(ctx, ev);
      renderDock();
      break;
    }
    case 'session':
      state.activeSession = (ev.path || '').split(/[\\/]/).pop() || null;
      finishRunning(ctx);
      break;
    case 'done':
      removeAllCursors(ctx);
      finishRunning(ctx);
      renderDock();
      break;
  }
}

/* ---------- dock komposer: statistik langsung ---------- */
function fmtTokens(n) {
  n = Number(n) || 0;
  if (n < 1000) return String(n);
  if (n < 1000000) { const v = n / 1000; return (v >= 100 ? Math.round(v) : Math.round(v * 10) / 10) + 'K'; }
  const v = n / 1000000; return (v >= 100 ? Math.round(v) : Math.round(v * 10) / 10) + 'M';
}
function fmtExact(n) { return (Number(n) || 0).toLocaleString('en-US'); }
function cacheHitPercent() {
  const u = state.live;
  const prompt = u.prompt || 0;
  const cached = u.cacheRead || 0;
  if (!prompt || !cached) return null;
  const pct = Math.min(100, cached * 100 / prompt);
  if (pct >= 99.95) return '100';
  return pct.toFixed(1).replace(/\.0$/, '');
}
function clearContext() {
  state.live.ctx = null;
  state.contextDetailsFresh = false;
  if (els.ctxMeter) {
    els.ctxMeter.textContent = '0%';
    els.ctxMeter.title = 'Konteks terpakai 0% · ~0 / 0 tok · 0 pesan';
    els.ctxMeter.setAttribute('aria-label', '0% konteks terpakai');
    els.ctxMeter.classList.remove('warn');
    els.ctxMeter.dataset.percent = '0';
  }
  if (els.ctxMeterSettings) els.ctxMeterSettings.textContent = '0 / 0 (~0%)';
  if (els.dockDialog && els.dockDialog.dataset.title === 'Konteks terpakai') dockDialog('', null);
}
function resetLive(clearContextState = false) {
  state.live = { turns: 0, steps: 0, stepStart: 0, stepMs: 0, tokens: 0, prompt: 0, completion: 0, total: 0,
    cacheRead: 0, cacheWrite: 0, llmMs: 0, toolMs: 0, ttftMs: 0, ttftSteps: 0, decodeMs: 0, decodeTokens: 0,
    usage: null, ctx: clearContextState ? null : state.live.ctx };
  if (clearContextState) clearContext();
}
function renderContext(c, isLive = false) {
  if (!c) return;
  if (isLive) state.contextDetailsFresh = true;
  if (!state.contextDetailsFresh) {
    c = { tokens: c.tokens, limit: c.limit, messages: c.messages };
  }
  // Gabungkan dengan data SSE yang lebih rinci: polling /api/config hanya
  // mengirim tokens/limit/messages, jangan menimpa system/tools/chat.
  const prev = state.live.ctx || {};
  const merged = { ...prev, ...c };
  if (c.system === undefined && prev.system !== undefined) merged.system = prev.system;
  if (c.tools === undefined && prev.tools !== undefined) merged.tools = prev.tools;
  if (c.chat === undefined && prev.chat !== undefined) merged.chat = prev.chat;
  state.live.ctx = merged;
  c = merged;
  const pct = c.limit ? Math.round((c.tokens || 0) * 100 / c.limit) : 0;
  const text = `${c.tokens || 0} / ${c.limit || 0} (~${pct}%)`;
  if (els.ctxMeter) {
    els.ctxMeter.textContent = pct + '%';
    els.ctxMeter.title = `Konteks terpakai ${pct}% · ~${fmtTokens(c.tokens)} / ${fmtTokens(c.limit)} tok · ${c.messages || 0} pesan`;
    els.ctxMeter.setAttribute('aria-label', `${pct}% konteks terpakai`);
    els.ctxMeter.classList.toggle('warn', pct >= 80);
  }
  if (els.ctxMeterSettings) els.ctxMeterSettings.textContent = text;
  if (els.ctxMeter) els.ctxMeter.dataset.percent = String(pct);
}
function renderDock() {
  const l = state.live;
  const hasActivity = l.turns > 0 || l.steps > 0;
  if (els.activityPill) {
    els.activityPill.classList.toggle('hidden', !hasActivity);
    if (hasActivity) {
      const tps = l.decodeMs > 0 ? (l.decodeTokens / (l.decodeMs / 1000)) : 0;
      const tpsText = tps > 0 ? (tps >= 10 ? Math.round(tps) : (Math.round(tps * 10) / 10)) + ' tok/s' : '';
      const nTurns = document.querySelectorAll('#thread .msg.user').length || l.turns;
      const counts = `${nTurns} putaran ${l.steps} langkah`;
      els.activityPill.textContent = tpsText ? `${counts} · ${tpsText}` : counts;
      els.activityPill.setAttribute('aria-label', tpsText ? `${counts}, ${tpsText}` : counts);
    }
  }
  if (els.ctxMeter) {
    const pct = Number(els.ctxMeter.dataset.percent || 0);
    els.ctxMeter.textContent = pct < 1 ? '<1%' : pct + '%';
  }
  if (els.usagePill) {
    const hasUsage = (l.total || 0) > 0 || (l.prompt || 0) > 0 || (l.completion || 0) > 0;
    els.usagePill.classList.toggle('hidden', !hasUsage);
    if (hasUsage) {
      const ch = cacheHitPercent();
      const inputTotal = (l.prompt || 0) + (l.cacheRead || 0) + (l.cacheWrite || 0);
      const total = fmtTokens(l.total || (inputTotal + l.completion));
      els.usagePill.textContent = ch !== null ? `${total} · Hit cache ${ch}%` : total;
      els.usagePill.setAttribute('aria-label', els.usagePill.textContent);
    }
  }
}
function renderUsageNote(ctx, ev) {
  // baris ringkas di bawah jawaban per turn (dipertahankan untuk transparansi)
  const d = document.createElement('div');
  d.className = 'usage-note';
  const ch = ev.cache_read && ev.prompt ? Math.round(ev.cache_read * 100 / ev.prompt) : null;
  const parts = [`${fmtTokens(ev.prompt)} token masuk`, `${fmtTokens(ev.completion)} token keluar`];
  if (ch !== null) parts.push(`cache hit ${ch}%`);
  parts.push(`${ev.turns} putaran`);
  if (ev.decode_ms > 0 && ev.decode_tokens > 0) parts.push(`${Math.round(ev.decode_tokens / (ev.decode_ms / 1000))} tok/s`);
  d.textContent = parts.join(' · ');
  ctx.bubble.appendChild(d);
}
function dockDialog(title, rows) {
  const d = els.dockDialog;
  if (d.classList.contains('hidden') && d.dataset.title === title && rows === null) return;
  if (rows === null) { d.classList.add('hidden'); d.innerHTML = ''; d.dataset.title = ''; return; }
  d.dataset.title = title;
  d.innerHTML = '';
  const h = document.createElement('div'); h.className = 'dock-dialog-title'; h.textContent = title; d.appendChild(h);
  for (const [k, v] of rows) {
    const row = document.createElement('div'); row.className = 'dock-dialog-row';
    const kk = document.createElement('span'); kk.className = 'k'; kk.textContent = k;
    const vv = document.createElement('span'); vv.className = 'v'; vv.textContent = v;
    row.append(kk, vv); d.appendChild(row);
  }
  d.classList.remove('hidden');
}
if (els.activityPill) els.activityPill.onclick = (e) => {
  e.stopPropagation();
  const l = state.live;
  if (els.dockDialog.dataset.title === 'Statistik sesi' && !els.dockDialog.classList.contains('hidden')) return dockDialog('', null);
  const tps = l.decodeMs > 0 ? l.decodeTokens / (l.decodeMs / 1000) : 0;
  const rows = [
    ['Waktu LLM', fmtDur(l.llmMs || 0)],
    ['Waktu tool', fmtDur(l.toolMs || 0)],
  ];
  if (l.ttftSteps > 0) rows.push(['Rata-rata waktu ke token pertama (TTFT)', fmtDur(l.ttftMs / l.ttftSteps)]);
  if (tps > 0) rows.push(['Token per detik (TPS)', (tps >= 10 ? Math.round(tps) : Math.round(tps * 10) / 10) + ' tok/s']);
  const userTurns = document.querySelectorAll('#thread .msg.user').length;
  const nTurns = userTurns || l.turns;
  dockDialog(`Statistik sesi · ${nTurns} putaran ${l.steps} langkah`, rows);
};
if (els.usagePill) els.usagePill.onclick = (e) => {
  e.stopPropagation();
  const l = state.live;
  if (els.dockDialog.dataset.title === 'Pemakaian token' && !els.dockDialog.classList.contains('hidden')) return dockDialog('', null);
  const ch = cacheHitPercent();
  const rows = [];
  if (ch !== null) rows.push(['Hit cache', ch + '%']);
  rows.push(['Masukan', fmtExact(l.prompt) + ' tok']);
  rows.push(['Masukan dari cache', fmtExact(l.cacheRead) + ' tok']);
  if (l.cacheWrite) rows.push(['Tulis ke cache', fmtExact(l.cacheWrite) + ' tok']);
  rows.push(['Keluaran', fmtExact(l.completion) + ' tok']);
  const total = l.total || (l.prompt + l.completion);
  rows.push(['Total', fmtExact(total) + ' tok']);
  dockDialog(`Pemakaian token · ${fmtExact(total)} tok`, rows);
};
if (els.ctxMeter) els.ctxMeter.onclick = (e) => {
  e.stopPropagation();
  const c = state.live.ctx || (!state.contextDetailsFresh ? { tokens: 0, limit: 0, messages: 0 } : state.config.context) || { tokens: 0, limit: 0, messages: 0 };
  if (els.dockDialog.dataset.title === 'Konteks terpakai' && !els.dockDialog.classList.contains('hidden')) return dockDialog('', null);
  const pct = c.limit ? Math.round((c.tokens || 0) * 100 / c.limit) : 0;
  const rows = [
    ['Konteks terpakai', pct + '%'],
    ['Terpakai', '~' + fmtTokens(c.tokens || 0) + ' tok'],
    ['Batas konteks', fmtTokens(c.limit || 0) + ' tok'],
  ];
  if (c.system !== undefined) rows.push(['Prompt sistem', fmtTokens(c.system) + ' tok']);
  if (c.tools !== undefined) rows.push(['Skema tool', fmtTokens(c.tools) + ' tok']);
  if (c.chat !== undefined) rows.push(['Percakapan', fmtTokens(c.chat) + ' tok']);
  rows.push(['Jumlah pesan', String(c.messages || 0)]);
  dockDialog('Konteks terpakai', rows);
};
document.addEventListener('click', (e) => {
  if (els.dockDialog && !els.dockDialog.classList.contains('hidden') && !e.target.closest('.composer-dock')) dockDialog('', null);
});

function relTime(iso) {
  if (!iso) return '';
  const t = new Date(iso).getTime();
  if (!t) return '';
  const d = Math.max(0, Date.now() - t);
  const m = Math.floor(d / 60000);
  if (m < 1) return 'baru saja';
  if (m < 60) return m + 'm';
  const h = Math.floor(m / 60);
  if (h < 24) return h + 'j';
  const dd = Math.floor(h / 24);
  return dd + 'h';
}

function setTitle(t) {
  const s = (t || '').replace(/\s+/g, ' ').trim();
  if (els.sessionTitle) els.sessionTitle.textContent = s ? (s.length > 46 ? s.slice(0, 46) + '…' : s) : '';
}

/* ---------- sessions ---------- */
async function loadSessions() {
  try {
    const response = await fetch('/api/sessions');
    if (!response.ok) throw new Error(`HTTP ${response.status}`);
    const j = await response.json();
    state.sessions = j.sessions || [];
    renderSessions();
  } catch (_) {}
}

const ARCHIVE_KEY = 'cfcode-archived-v1';
function loadArchived() {
  try {
    const j = JSON.parse(localStorage.getItem(ARCHIVE_KEY) || '{}');
    return j && typeof j === 'object' && !Array.isArray(j) ? j : {};
  } catch (_) { return {}; }
}
function saveArchived(a) { try { localStorage.setItem(ARCHIVE_KEY, JSON.stringify(a)); } catch (_) {} }
function archiveSession(s) {
  const a = loadArchived();
  a[s.name] = { title: s.title || s.name, at: new Date().toISOString() };
  saveArchived(a);
  if (state.activeSession === s.name) state.activeSession = null;
  renderSessions();
  toast('Chat diarsipkan — lihat Pengaturan → Chat diarsipkan');
}
function restoreArchived(name) {
  const a = loadArchived();
  delete a[name];
  saveArchived(a);
  renderSessions();
  if (state.page === 'settings') renderSettingsPage();
}

function renderSessions() {
  const q = (els.sessionSearch.value || '').toLowerCase();
  const archived = loadArchived();
  const list = state.sessions.filter((s) => !archived[s.name] && (!q || (s.title || '').toLowerCase().includes(q) || s.name.includes(q)));
  els.sessions.innerHTML = '';
  if (!list.length) {
    els.sessions.innerHTML = `<div class="sessions-empty">${q ? 'Tidak ada yang cocok' : 'Belum ada sesi'}</div>`;
    return;
  }
  for (const s of list) {
    const row = document.createElement('div');
    row.className = 'session-row' + (s.name === state.activeSession ? ' active' : '');
    const b = document.createElement('button');
    b.className = 'session';
    b.textContent = s.title || s.name;
    b.title = `${s.title || s.name}\n${s.turns} putaran · ${s.updated || ''}`;
    b.onclick = () => openSession(s.name);
    row.appendChild(b);

    const tm = document.createElement('span');
    tm.className = 'session-time';
    tm.textContent = relTime(s.updated);
    row.appendChild(tm);

    const acts = document.createElement('div');
    acts.className = 'session-actions';
    const mk = (label, title, fn) => {
      const x = document.createElement('button');
      x.className = 'session-act';
      x.textContent = label;
      x.title = title;
      x.setAttribute('aria-label', title);
      x.onclick = (e) => { e.stopPropagation(); fn(); };
      return x;
    };
    acts.appendChild(mk('✎', 'Ganti nama', () => renameSession(s)));
    acts.appendChild(mk('⤓', 'Ekspor Markdown', () => exportSession(s)));
    acts.appendChild(mk('▤', 'Arsipkan chat', () => archiveSession(s)));
    acts.appendChild(mk('✕', 'Hapus sesi', () => deleteSession(s)));
    row.appendChild(acts);
    els.sessions.appendChild(row);
  }
}

async function renameSession(s) {
  const cur = s.title || '';
  const next = prompt('Nama baru untuk sesi ini:', cur);
  if (next === null) return;
  try {
    const r = await fetch('/api/sessions/rename', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ name: s.name, title: next }),
    });
    const j = await r.json();
    if (!r.ok) return toast(j.error || 'Gagal mengganti nama');
    if (state.activeSession === s.name) setTitle(j.title || '');
    await loadSessions();
  } catch (_) { toast('Server tidak terjangkau'); }
}

function exportSession(s) {
  const a = document.createElement('a');
  a.href = '/api/sessions/export?name=' + encodeURIComponent(s.name);
  a.download = s.name.replace(/\.json$/, '') + '.md';
  document.body.appendChild(a);
  a.click();
  a.remove();
}

async function deleteSession(s) {
  if (!confirm('Hapus sesi "' + (s.title || s.name) + '"?')) return;
  if (state.busy) {
    toast('Menghentikan permintaan lalu menghapus sesi…');
    await abortAndWaitIdle();
  }
  try {
    const r = await fetch('/api/sessions/delete', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ name: s.name }),
    });
    const j = await r.json();
    if (!r.ok) return toast(j.error || 'Gagal menghapus sesi');
    if (state.activeSession === s.name) {
      els.thread.innerHTML = '';
      state.activeSession = null;
      state.contextGeneration++;
      resetLive(true);
      setTitle('');
      showEmpty(true);
      // Server juga harus lupa konteks sesi yang dihapus.
      try { await fetch('/api/reset', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: '{}' }); } catch (_) {}
      await loadConfig();
    }
    await loadSessions();
    toast('Sesi dihapus');
  } catch (_) { toast('Server tidak terjangkau'); }
}

// Sesi lama (sebelum Subs disimpan) hanya punya penanda mentah di text.
// Buang penandanya supaya tidak tampil ke user; sesi baru memakai blok sub.
function displayText(m) {
  const t = m.text || '';
  if (m.role === 'assistant' && !(m.subs && m.subs.length) && t.startsWith('[hasil backend eksternal]\n')) {
    return t.slice('[hasil backend eksternal]\n'.length).trim();
  }
  return t;
}

async function openSession(name) {
  if (state.loadingSession) return;
  if (state.busy) {
    toast('Menghentikan permintaan lalu membuka sesi…');
    await abortAndWaitIdle();
  }
  closePage();
  state.loadingSession = true;
  state.contextGeneration++;
  const contextGeneration = state.contextGeneration;
  resetLive(true);
  try {
    const r = await fetch('/api/sessions/load', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ name }),
    });
    const j = await r.json();
    if (contextGeneration !== state.contextGeneration) return;
    if (!r.ok) return toast(j.error || 'Gagal memuat sesi');
    state.activeSession = j.name;
    state.selected.clear();
    renderBackends();
    renderDock();
    els.thread.innerHTML = '';
    showEmpty(false);
    const firstUser = (j.messages || []).find((m) => m.role === 'user');
    setTitle(firstUser ? firstUser.text : '');
    for (const m of (j.messages || [])) {
      if (m.role === 'user') { addUser(m.text, m.images); continue; }
      const ctx = addAssistant();
      if (m.subs && m.subs.length) {
        // Render ulang hasil fan-out backend eksternal sebagai blok sub (sama
        // seperti saat live), bukan penanda mentah "[hasil backend eksternal]".
        for (const sb of m.subs) {
          const sub = addSubBlock(ctx, sb.name);
          sub.raw = sb.text || '';
          sub.mdEl.classList.remove('cursor');
          sub.mdEl.innerHTML = md(sub.raw);
          sub.closed = true;
          sub.st.textContent = sb.error ? 'gagal: ' + sb.error : `${sb.chars != null ? sb.chars : (sb.text || '').length} karakter`;
        }
        continue;
      }
      ctx.raw = displayText(m);
      ctx.mdEl.innerHTML = md(ctx.raw);
      for (const t of (m.tools || [])) {
        const card = addToolCard(ctx, t.name, (t.args || '').replace(/\s+/g, ' ').slice(0, 140));
        card.state.textContent = 'tersimpan';
        card.el.classList.add('ok');
      }
    }
    scrollBottom();
    renderSessions();
    closeSidebarMobile();
  } catch (e) {
    if (contextGeneration === state.contextGeneration) toast('Gagal memuat sesi: ' + e.message);
  } finally {
    if (contextGeneration === state.contextGeneration) state.loadingSession = false;
  }
}

els.sessionSearch.addEventListener('input', renderSessions);

/* ---------- model picker ---------- */
function modelsSignature() {
  const c = state.config || {};
  return (c.base_url || '') + '|' + (c.has_key ? '1' : '0');
}

async function loadModels(force) {
  const sig = modelsSignature();
  const fresh = state.modelsSig === sig && state.modelsAt && (Date.now() - state.modelsAt) < 60000;
  if (!force && fresh && state.models.length) return;
  state.modelsLoading = true;
  try {
    const response = await fetch('/api/models');
    let j = {};
    try { j = await response.json(); } catch (_) {}
    if (!response.ok) throw new Error(j.error || ('HTTP ' + response.status));
    state.models = Array.isArray(j.models) ? j.models : [];
    state.modelsError = '';
    state.modelsSig = sig;
    state.modelsAt = Date.now();
  } catch (e) {
    state.models = [];
    state.modelsError = (e && e.message) || 'gagal memuat daftar model';
    state.modelsSig = '';
  } finally {
    state.modelsLoading = false;
  }
  renderModelList(els.modelSearch ? els.modelSearch.value : '');
  const dl = $('#modelDatalist');
  if (dl) {
    dl.innerHTML = '';
    state.models.forEach((id) => { const o = document.createElement('option'); o.value = id; dl.appendChild(o); });
  }
}

function renderModelList(q) {
  const list = state.models.filter((id) => !q || id.toLowerCase().includes(q.toLowerCase()));
  els.modelList.innerHTML = '';
  if (!list.length) {
    const msg = state.modelsLoading ? 'Memuat model…' : (state.modelsError ? 'Gagal memuat model: ' + state.modelsError : 'Tidak ada model.');
    const d = document.createElement('div');
    d.className = 'sessions-empty';
    d.textContent = msg;
    els.modelList.appendChild(d);
    return;
  }
  for (const id of list) {
    const b = document.createElement('button');
    b.className = 'model-item' + (id === state.config.model ? ' active' : '');
    b.textContent = id;
    b.onclick = async () => {
      els.modelPop.classList.add('hidden');
      const ok = await saveConfig({ model: id });
      toast(ok ? 'Model → ' + id : 'Gagal mengganti model');
    };
    els.modelList.appendChild(b);
  }
}

els.modelBtn.onclick = async (e) => {
  e.stopPropagation();
  const willOpen = els.modelPop.classList.contains('hidden');
  els.modelPop.classList.toggle('hidden');
  if (willOpen) {
    els.modelSearch.value = '';
    renderModelList('');
    els.modelSearch.focus();
    await loadModels();
    renderModelList(els.modelSearch.value);
  }
};
els.modelSearch.addEventListener('input', () => renderModelList(els.modelSearch.value));
document.addEventListener('click', (e) => {
  if (!e.target.closest('.model-wrap')) els.modelPop.classList.add('hidden');
  if (els.plusPop && !e.target.closest('.plus-wrap')) els.plusPop.classList.add('hidden');
  if (els.morePop && !e.target.closest('.more-wrap')) els.morePop.classList.add('hidden');
  document.querySelectorAll('.pop-menu').forEach((m) => { if (!e.target.closest('.menu-wrap')) m.classList.add('hidden'); });
});
if (els.plusBtn) els.plusBtn.onclick = (e) => { e.stopPropagation(); els.plusPop.classList.toggle('hidden'); };

/* ---------- config ---------- */
async function saveConfig(patch) {
  try {
    const r = await fetch('/api/config', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(patch),
    });
    if (!r.ok) {
      let msg = '';
      try { const j = await r.json(); msg = j.error || ''; } catch (_) {}
      state.configError = msg || ('HTTP ' + r.status);
      await loadConfig();
      return false;
    }
    state.configError = '';
    await loadConfig();
    return true;
  } catch (_) {
    toast('Server tidak terjangkau');
    state.configError = 'server tidak terjangkau';
    await loadConfig().catch(() => {});
    return false;
  }
}

async function loadConfig() {
  const contextGeneration = state.contextGeneration;
  try {
    const cfgResp = await fetch('/api/config');
    if (!cfgResp.ok) {
      // Token sesi tidak valid/kedaluwarsa → server membalas 401.
      // Host/Origin ditolak → 403. Tampilkan pesan yang benar, sekali saja.
      if (cfgResp.status === 401 || cfgResp.status === 403) {
        const msg = cfgResp.status === 401
          ? 'Sesi web kedaluwarsa — muat ulang aplikasi'
          : 'Akses web ditolak (host/origin tidak diizinkan)';
        if (!state.authToastShown) {
          state.authToastShown = true;
          toast(msg, 4000);
        }
        throw new Error(msg);
      }
      throw new Error(`HTTP ${cfgResp.status}`);
    }
    const c = await cfgResp.json();
    state.config = c;
    state.planMode = !!c.plan_mode;
    if (state.ultracode === undefined || !state._ultraInit) {
      try { const ur = await fetch('/api/ultracode'); if (ur.ok) { state.ultracode = !!(await ur.json()).enabled; state._ultraInit = true; renderUltraPill(); } } catch (_) {}
    }
    renderPermPill();
    if (els.planPill) {
      els.planPill.classList.toggle('active', state.planMode);
      els.planPill.setAttribute('aria-pressed', state.planMode ? 'true' : 'false');
      els.planPill.title = state.planMode
        ? 'Mode rencana AKTIF — tool yang mengubah diblokir. Klik untuk mematikan.'
        : 'Mode rencana: agent hanya membaca dan menyusun rencana';
    }
    // Sinkronkan status busy dari server: tab/jendela lain bisa sedang
    // menjalankan turn (tombol kirim harus jadi Berhenti, bukan mengirim baru).
    if (c.busy !== state.busyFromServer) {
      state.busyFromServer = !!c.busy;
    }
    const inJustFinished = state.justFinishedAt && (Date.now() - state.justFinishedAt) < 1500;
    if (typeof c.busy === 'boolean' && !state.current && !(c.busy && inJustFinished)) {
      if (c.busy && !state.busy) {
        state.busy = true;
        state.aborting = false;
        els.send.classList.add('stop');
        els.send.title = 'Berhenti';
      } else if (!c.busy && state.busy) {
        state.busy = false;
        state.aborting = false;
        els.send.classList.remove('stop');
        els.send.title = '';
      }
    }
    els.modelName.textContent = c.model || 'model';
    if (c.workspace) {
      const parts = c.workspace.split(/[\\/]/).filter(Boolean);
      const base = parts[parts.length - 1] || c.workspace;
      els.wsName.textContent = base;
      els.wsName.title = c.workspace;
      if (els.projectName) { els.projectName.textContent = base; els.projectName.title = c.workspace; }
    }
    if (c.context && !state.loadingSession && contextGeneration === state.contextGeneration) renderContext(c.context);
    // Jangan timpa isian modal Pengaturan saat modal sedang terbuka: polling
    // /api/config tiap 2,5 detik bisa menghapus ketikan user (max_turns,
    // context_limit, full_access, dll) sebelum tombol Simpan ditekan.
    const settingsOpen = els.settings && !els.settings.classList.contains('hidden');
    if (!settingsOpen) {
      const sFull = $('#sFull');
      if (sFull) sFull.checked = !!c.full_access;
      const sMaxTurns = $('#sMaxTurns');
      if (sMaxTurns && c.max_turns) sMaxTurns.value = c.max_turns;
      const sContextLimit = $('#sContextLimit');
      if (sContextLimit && c.context_limit) sContextLimit.value = c.context_limit;
    }
    // Jangan paksa buka Pengaturan: model tetap bisa dipilih & daftar plugin tetap jalan.
    if (!c.has_key && !state.keyToastShown) {
      state.keyToastShown = true;
      toast('API key belum diatur — buka Pengaturan (⚙) untuk mengisinya', 3500);
    }
  } catch (_) {}
}

/* ---------- tema ---------- */
const THEME_KEY = 'cfcode-theme';
function applyTheme(t) {
  const v = t === 'light' || t === 'dark' ? t : '';
  if (v) document.documentElement.setAttribute('data-theme', v);
  else document.documentElement.removeAttribute('data-theme');
}
applyTheme((() => { try { return localStorage.getItem(THEME_KEY) || 'system'; } catch (_) { return 'system'; } })());

/* ---------- settings modal ---------- */
async function openSettings() {
  let c = state.config;
  if (!c.model) {
    try {
      const r = await fetch('/api/config');
      if (!r.ok) throw new Error('HTTP ' + r.status);
      c = await r.json();
    } catch (_) {
      toast('Gagal memuat pengaturan');
      return;
    }
  }
  $('#sBase').value = c.base_url || '';
  $('#sModel').value = c.model || '';
  $('#sAuto').checked = !!(c.auto_approve || c.approve_always);
  $('#sFull').checked = !!c.full_access;
  if ($('#sMaxTurns')) $('#sMaxTurns').value = c.max_turns || 200;
  if ($('#sContextLimit')) $('#sContextLimit').value = c.context_limit || 100000;
  $('#keyState').textContent = c.has_key ? '(tersimpan)' : '(belum diisi)';
  const th = $('#sTheme');
  if (th) { try { th.value = localStorage.getItem(THEME_KEY) || 'system'; } catch (_) { th.value = 'system'; } }
  $('#sKey').value = '';
  if (els.settings.classList.contains('hidden')) settingsReturnFocus = document.activeElement;
  els.settings.classList.remove('hidden');
  els.scrim.classList.remove('hidden');
  const firstField = $('#sBase');
  if (firstField) firstField.focus();
  if (!state.models.length) loadModels();
}
let settingsReturnFocus = null;
function closeSettings() {
  els.settings.classList.add('hidden');
  els.scrim.classList.add('hidden');
  if (settingsReturnFocus && typeof settingsReturnFocus.focus === 'function') {
    try { settingsReturnFocus.focus(); } catch (_) {}
  }
  settingsReturnFocus = null;
}
// Trap Tab di dalam modal Pengaturan (aria-modal=true).
els.settings.addEventListener('keydown', (e) => {
  if (e.key !== 'Tab') return;
  const focusables = Array.from(els.settings.querySelectorAll('button, input, select, textarea, [href], [tabindex]:not([tabindex="-1"])'))
    .filter((el) => !el.disabled && el.offsetParent !== null);
  if (!focusables.length) return;
  const first = focusables[0];
  const last = focusables[focusables.length - 1];
  if (e.shiftKey && document.activeElement === first) { e.preventDefault(); last.focus(); }
  else if (!e.shiftKey && document.activeElement === last) { e.preventDefault(); first.focus(); }
});
$('#openSettings').onclick = () => { closeSidebarMobile(); state.page === 'settings' ? closePage() : openPage('settings'); };
$('#settingsClose').onclick = closeSettings;
$('#settingsClose2').onclick = closeSettings;
els.scrim.onclick = () => { closeProfile(); closeSettings(); closeSidebarMobile(); if (!els.rpanel.classList.contains('hidden')) closePanel(); };
$('#settingsSave').onclick = async () => {
  const th = $('#sTheme');
  if (th) { try { localStorage.setItem(THEME_KEY, th.value); } catch (_) {} applyTheme(th.value); }
  const shownAuto = !!(state.config.auto_approve || state.config.approve_always);
  const patch = {
    base_url: $('#sBase').value.trim(),
    model: $('#sModel').value.trim(),
    full_access: $('#sFull').checked,
  };
  // Hanya kirim auto_approve bila user benar-benar mengubah status yang tampil
  // (jangan sampai "Selalu izinkan" sesi ikut jadi auto_approve permanen).
  if ($('#sAuto').checked !== shownAuto) patch.auto_approve = $('#sAuto').checked;
  if ($('#sKey').value.trim()) patch.api_key = $('#sKey').value.trim();
  const mtRaw = $('#sMaxTurns')?.value ?? '';
  const mt = parseInt(mtRaw, 10);
  if (String(mtRaw).trim() !== '' && (!Number.isFinite(mt) || mt < 1 || mt > 1000)) {
    return toast('Batas max_turns harus 1..1000');
  }
  if (Number.isFinite(mt) && mt >= 1 && mt <= 1000) patch.max_turns = mt;
  const clRaw = $('#sContextLimit')?.value ?? '';
  const cl = parseInt(clRaw, 10);
  if (String(clRaw).trim() !== '' && (!Number.isFinite(cl) || cl < 1000 || cl > 10000000)) {
    return toast('Batas konteks harus 1000..10000000');
  }
  if (Number.isFinite(cl) && cl >= 1000 && cl <= 10000000) patch.context_limit = cl;
  if (!(await saveConfig(patch))) {
    return toast('Gagal menyimpan pengaturan' + (state.configError ? ': ' + state.configError : ''));
  }
  $('#sKey').value = '';
  // API key / base URL bisa berubah → daftar model lama tidak berlaku; tarik ulang.
  state.models = [];
  state.modelsSig = '';
  state.modelsError = '';
  closeSettings();
  toast('Pengaturan tersimpan — memuat model…');
  loadModels(true).then(() => {
    if (state.models.length) toast(state.models.length + ' model dimuat');
    else if (state.modelsError) toast('Gagal memuat model: ' + state.modelsError, 3500);
  });
};

/* ---------- profil & pemakaian ---------- */
let profileReturnFocus = null;
function fmtUsd(n) { return '$' + (Number(n) || 0).toFixed(2); }
function fmtInt(n) { return (Number(n) || 0).toLocaleString('en-US'); }

function renderProfile(u) {
  const bar = $('#pfBar');
  const qt = $('#pfQuotaText');
  const reset = $('#pfReset');
  const note = $('#pfNote');
  const box = $('#pfModels');
  $('#pfKey').textContent = u.key_masked || '—';
  $('#pfName').textContent = u.key_name || '';
  box.innerHTML = '';
  const tokEl = $('#pfTokens');
  if (tokEl) tokEl.textContent = '';
  if (!u || !u.available) {
    bar.style.width = '0%';
    bar.classList.remove('warn', 'unlimited');
    qt.textContent = 'Pemakaian tidak tersedia';
    reset.textContent = '';
    $('#pfToday').textContent = '—';
    $('#pf7d').textContent = '—';
    $('#pfTotal').textContent = '—';
    note.textContent = (u && u.reason) || '';
    return;
  }
  const q = u.quota;
  bar.classList.remove('warn', 'unlimited');
  if (q && q.unlimited) {
    bar.style.width = '100%';
    bar.classList.add('unlimited');
    qt.textContent = 'Tanpa batas · terpakai ' + fmtInt(q.used) + ' token';
    reset.textContent = '';
  } else if (q && q.quota > 0) {
    const pct = Math.max(0, Math.min(100, Number(q.pct) || 0));
    bar.style.width = pct + '%';
    if (pct >= 80) bar.classList.add('warn');
    qt.textContent = fmtInt(q.used) + ' / ' + fmtInt(q.quota) + ' token (' + pct.toFixed(1) + '%) · sisa ' + fmtInt(q.remaining);
    reset.textContent = q.reset_at ? ('reset ' + new Date(q.reset_at).toLocaleString()) : '';
  } else {
    bar.style.width = '0%';
    qt.textContent = 'Tidak ada data kuota';
    reset.textContent = '';
  }
  $('#pfToday').textContent = fmtInt(u.today && u.today.requests) + ' req · ' + fmtTokens((u.today && u.today.tokens) || 0) + ' tok · ' + fmtUsd(u.today && u.today.cost);
  $('#pf7d').textContent = fmtInt(u.last_7d && u.last_7d.requests) + ' req · ' + fmtTokens((u.last_7d && u.last_7d.tokens) || 0) + ' tok · ' + fmtUsd(u.last_7d && u.last_7d.cost);
  $('#pfTotal').textContent = fmtInt(u.requests) + ' req · ' + fmtTokens(u.tokens_total || 0) + ' tok';
  const models = Array.isArray(u.models) ? u.models.slice(0, 5) : [];
  if (!models.length) {
    box.textContent = 'Belum ada pemakaian model.';
  } else {
    for (const m of models) {
      const row = document.createElement('div');
      row.className = 'prof-model';
      const b = document.createElement('b');
      b.textContent = m.model || '?';
      const s = document.createElement('span');
      s.className = 'muted small';
      s.textContent = fmtInt(m.requests) + ' req · ' + fmtTokens(m.tokens_total || 0) + ' tok';
      row.appendChild(b);
      row.appendChild(s);
      box.appendChild(row);
    }
  }
  if (tokEl) {
    tokEl.textContent = 'Token: ' + fmtInt(u.tokens_in) + ' masuk · ' + fmtInt(u.tokens_out) + ' keluar · ' + fmtInt(u.tokens_cached) + ' cache';
  }
  const upd = u.fetched_at ? 'Diperbarui ' + new Date(u.fetched_at).toLocaleString() : '';
  const blockNote = u.blocked && u.reason ? 'Akses dibatasi: ' + u.reason : '';
  note.textContent = [blockNote, upd].filter(Boolean).join(' · ');
}

async function loadUsage(fresh) {
  const note = $('#pfNote');
  if (note) note.textContent = 'Memuat…';
  try {
    const r = await fetch('/api/usage' + (fresh ? '?fresh=1' : ''));
    if (!r.ok) throw new Error('HTTP ' + r.status);
    renderProfile(await r.json());
  } catch (e) {
    renderProfile({ available: false, reason: 'Gagal memuat pemakaian: ' + e.message });
  }
}

async function loadDesktopDiagnostics() {
  const diag = $('#pfDiag'); if (!diag) return;
  diag.innerHTML='';
  const title=document.createElement('div'); title.className='section-label'; title.textContent='Diagnostik Desktop'; diag.appendChild(title);
  if (!window.cfcodeDesktop?.diagnostics) { diag.classList.add('hidden'); return; }
  diag.classList.remove('hidden');
  const d=await window.cfcodeDesktop.diagnostics();
  for (const [label,value] of [['Aplikasi',d.app_version],['Server lokal',d.server_version],['Workspace',d.workspace],['Status',d.server_status],['Log',d.log_path]]) { const row=document.createElement('div'); row.className='diag-row'; const b=document.createElement('b'); b.textContent=label; const v=document.createElement('span'); v.textContent=String(value||'—'); row.append(b,v); diag.appendChild(row); }
  const actions=document.createElement('div'); actions.className='diag-actions'; const copy=document.createElement('button'); copy.className='btn ghost'; copy.textContent='Salin laporan'; copy.onclick=async()=>{try{await navigator.clipboard.writeText(JSON.stringify(d,null,2));toast('Laporan diagnostik disalin')}catch(_){toast('Gagal menyalin laporan')}}; actions.appendChild(copy);
  if(window.cfcodeDesktop.restartServer){const restart=document.createElement('button');restart.className='btn ghost';restart.textContent='Restart server lokal';restart.onclick=async()=>{if(!confirm('Restart server lokal? Permintaan berjalan akan terhenti.'))return;try{const r=await window.cfcodeDesktop.restartServer();toast(r?.ok?'Server lokal direstart':(r?.error||'Restart gagal'))}catch(e){toast(e.message||'Restart gagal')}};actions.appendChild(restart)}
  diag.appendChild(actions);
}

function openProfile() {
  const m = $('#profileModal');
  if (!m) return;
  const wasHidden = m.classList.contains('hidden');
  if (wasHidden) profileReturnFocus = document.activeElement;
  m.classList.remove('hidden');
  els.scrim.classList.remove('hidden');
  if (wasHidden) $('#profileClose')?.focus();
  const b = $('#pfOpenFolder');
  if (b) b.classList.toggle('hidden', !(window.cfcodeDesktop && window.cfcodeDesktop.openWorkspace));
  const b2 = $('#pfShowFolder');
  if (b2) b2.classList.toggle('hidden', !(window.cfcodeDesktop && window.cfcodeDesktop.showWorkspace));
  const b3 = $('#pfUpdate');
  if (b3) b3.classList.toggle('hidden', !(window.cfcodeDesktop && window.cfcodeDesktop.updates));
  loadUsage(true);
  loadDesktopDiagnostics().catch((e) => toast(e.message || 'Gagal memuat diagnostik'));
}

function closeProfile() {
  const m = $('#profileModal');
  if (!m || m.classList.contains('hidden')) return;
  m.classList.add('hidden');
  if (els.settings.classList.contains('hidden') && els.rpanel.classList.contains('hidden')) els.scrim.classList.add('hidden');
  if (profileReturnFocus && typeof profileReturnFocus.focus === 'function') {
    try { profileReturnFocus.focus(); } catch (_) {}
  }
  profileReturnFocus = null;
}
function trapModalFocus(modal, e) {
  if (e.key !== 'Tab') return;
  const focusables = Array.from(modal.querySelectorAll('button, input, select, textarea, [href], [tabindex]:not([tabindex="-1"])'))
    .filter((el) => !el.disabled && !el.hidden && getComputedStyle(el).display !== 'none' && getComputedStyle(el).visibility !== 'hidden');
  if (!focusables.length) {
    e.preventDefault();
    modal.focus();
    return;
  }
  const first = focusables[0];
  const last = focusables[focusables.length - 1];
  if (e.shiftKey && (document.activeElement === first || !modal.contains(document.activeElement))) {
    e.preventDefault();
    last.focus();
  } else if (!e.shiftKey && (document.activeElement === last || !modal.contains(document.activeElement))) {
    e.preventDefault();
    first.focus();
  }
}
$('#profileModal')?.addEventListener('keydown', (e) => trapModalFocus($('#profileModal'), e));
document.addEventListener('focusin', (e) => {
  const modal = $('#profileModal');
  if (!modal || modal.classList.contains('hidden') || modal.contains(e.target)) return;
  $('#profileClose')?.focus();
});

if ($('#profileBtn')) $('#profileBtn').onclick = () => { closeSidebarMobile(); openProfile(); };
if ($('#profileClose')) $('#profileClose').onclick = closeProfile;
if ($('#profileClose2')) $('#profileClose2').onclick = closeProfile;
if (window.cfcodeDesktop?.onServerStatus) window.cfcodeDesktop.onServerStatus((st) => {
  const banner=$('#desktopStatus'); if(!banner) return;
  banner.classList.toggle('hidden', st.status === 'recovered'); banner.textContent=st.message || 'Server lokal terputus';
  if(st.status === 'recovered') toast(st.message || 'Server tersambung kembali');
});
if ($('#pfRefresh')) $('#pfRefresh').onclick = () => loadUsage(true);
if ($('#pfOpenFolder')) $('#pfOpenFolder').onclick = async () => {
  try {
    const msg = await window.cfcodeDesktop.openWorkspace();
    if (msg) toast(String(msg));
  } catch (_) { toast('Gagal membuka folder workspace'); }
};
if ($('#pfShowFolder')) $('#pfShowFolder').onclick = async () => {
  try { await window.cfcodeDesktop.showWorkspace(); } catch (_) { toast('Gagal menampilkan folder'); }
};
if ($('#pfUpdate')) $('#pfUpdate').onclick = async () => {
  const upd = window.cfcodeDesktop && window.cfcodeDesktop.updates;
  if (!upd) return;
  try {
    const st = await upd.check();
    if (st.status === 'up-to-date') toast('Sudah versi terbaru (' + (st.version || '') + ')');
    else if (st.status === 'error') toast(st.message || 'Gagal memeriksa pembaruan');
    else if (st.status === 'available' || st.status === 'manual-available') toast('Pembaruan v' + st.version + ' tersedia — lihat banner di sidebar');
  } catch (_) { toast('Gagal memeriksa pembaruan'); }
};
window.__cfcodeOpenProfile = openProfile;

/* ---------- sidebar mobile ---------- */
function setSidebarA11y() {
  if (els.collapseSidebar) els.collapseSidebar.setAttribute('aria-expanded', String(!state.sbCollapsed));
  if (els.burger) els.burger.setAttribute('aria-expanded', String(window.innerWidth <= 820 ? els.sidebar.classList.contains('open') : !state.sbCollapsed));
}
function openSidebarMobile() { els.sidebar.classList.add('open'); els.scrim.classList.remove('hidden'); setSidebarA11y(); }
function closeSidebarMobile() {
  els.sidebar.classList.remove('open');
  const profOpen = $('#profileModal') && !$('#profileModal').classList.contains('hidden');
  if (els.settings.classList.contains('hidden') && !profOpen && els.rpanel.classList.contains('hidden')) els.scrim.classList.add('hidden');
  setSidebarA11y();
}
els.burger.onclick = () => {
  if (window.innerWidth <= 820) openSidebarMobile();
  else {
    applySidebar(false);
    try { localStorage.setItem(SB_KEY, '0'); } catch (_) {}
  }
};
const SB_KEY = 'cfcode-sidebar';
function applySidebar(collapsed) {
  state.sbCollapsed = !!collapsed;
  els.app.classList.toggle('sb-collapsed', state.sbCollapsed);
  const btn = els.collapseSidebar;
  const burger = els.burger;
  if (btn) {
    btn.setAttribute('aria-label', state.sbCollapsed ? 'Buka sidebar' : 'Ciutkan sidebar');
    btn.setAttribute('aria-expanded', String(!state.sbCollapsed));
    btn.title = state.sbCollapsed ? 'Buka sidebar' : 'Ciutkan sidebar';
  }
  if (burger) {
    burger.setAttribute('aria-label', 'Buka sidebar');
    burger.setAttribute('aria-expanded', String(!state.sbCollapsed));
  }
}
if (els.collapseSidebar) els.collapseSidebar.onclick = () => {
  applySidebar(!state.sbCollapsed);
  setSidebarA11y();
  try { localStorage.setItem(SB_KEY, state.sbCollapsed ? '1' : '0'); } catch (_) {}
};
if (els.burger) els.burger.setAttribute('aria-expanded', 'false');
try { applySidebar(localStorage.getItem(SB_KEY) === '1'); } catch (_) { applySidebar(false); }
setSidebarA11y();
if ($('#brandBtn')) $('#brandBtn').onclick = () => $('#newChat').click();
if (els.modePill) els.modePill.onclick = () => { cyclePermMode(); };
if (els.goalPill) els.goalPill.onclick = () => { stopGoal(); };
if (els.planPill) els.planPill.onclick = async () => {
  const next = !state.planMode;
  try {
    const r = await fetch('/api/plan-mode', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ enabled: next }) });
    const j = await r.json().catch(() => ({}));
    if (!r.ok) throw new Error(j.error || ('HTTP ' + r.status));
    state.planMode = !!j.enabled;
    els.planPill.classList.toggle('active', state.planMode);
    els.planPill.setAttribute('aria-pressed', state.planMode ? 'true' : 'false');
    els.planPill.title = state.planMode
      ? 'Mode rencana AKTIF — tool yang mengubah diblokir. Klik untuk mematikan.'
      : 'Mode rencana: agent hanya membaca dan menyusun rencana';
    toast(state.planMode ? 'Mode rencana aktif — agent hanya membaca dan menyusun rencana' : 'Mode rencana nonaktif');
  } catch (e) { toast('Gagal mengubah mode rencana: ' + (e.message || e)); }
};
if ($('#wsChip')) $('#wsChip').onclick = () => toast(state.config.workspace || 'workspace');
if (els.searchToggle) els.searchToggle.onclick = () => {
  els.wsRegion.classList.add('search-open');
  els.sessionSearch.classList.remove('hidden');
  els.sessionSearch.focus();
};
if (els.projectRow) els.projectRow.setAttribute('aria-expanded', 'true');
els.sessionSearch.addEventListener('keydown', (e) => {
  if (e.key === 'Escape') {
    els.sessionSearch.value = '';
    renderSessions();
    els.sessionSearch.classList.add('hidden');
    els.wsRegion.classList.remove('search-open');
  }
});
if (els.projectRow) els.projectRow.onclick = () => {
  state.wsCollapsed = !state.wsCollapsed;
  els.projectRow.classList.toggle('collapsed', state.wsCollapsed);
  els.projectRow.setAttribute('aria-expanded', String(!state.wsCollapsed));
  els.wsRegion.classList.toggle('sessions-hidden', state.wsCollapsed);
};
if ($('#pluginBtn')) $('#pluginBtn').onclick = () => { closeSidebarMobile(); state.page === 'plugins' ? closePage() : openPage('plugins'); };
if (els.autoBtn) els.autoBtn.onclick = () => { closeSidebarMobile(); state.page === 'automations' ? closePage() : openPage('automations'); };
if (els.connectorBtn) els.connectorBtn.onclick = () => { closeSidebarMobile(); state.page === 'connectors' ? closePage() : openPage('connectors'); };
if (els.pageBack) els.pageBack.onclick = () => closePage();
if (els.moreBtn) els.moreBtn.onclick = (e) => {
  e.stopPropagation();
  const pop = els.morePop;
  const willShow = pop.classList.contains('hidden');
  pop.classList.toggle('hidden');
  if (!willShow) return;
  // Saat sidebar diciutkan (rail 56px), popover absolute akan terpotong
  // overflow:hidden sidebar → posisikan fixed di samping tombol.
  if (els.app.classList.contains('sb-collapsed')) {
    const r = els.moreBtn.getBoundingClientRect();
    pop.classList.add('fixed-pop');
    pop.style.left = Math.round(r.right + 8) + 'px';
    pop.style.top = Math.round(r.top) + 'px';
  } else {
    pop.classList.remove('fixed-pop');
    pop.style.left = '';
    pop.style.top = '';
  }
};

/* ---------- new chat ---------- */
$('#newChat').onclick = async () => {
  stopGoal(true);
  state.msgQueue = [];
  state.attachments = [];
  renderAttachments();
  if (state.planMode) {
    try {
      await fetch('/api/plan-mode', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ enabled: false }) });
      state.planMode = false;
    } catch (_) {}
  }
  if (state.busy) {
    toast('Menghentikan permintaan lalu membuka sesi baru…');
    await abortAndWaitIdle();
  }
  try {
    const r = await fetch('/api/reset', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: '{}',
    });
    if (!r.ok) { toast('Gagal memulai sesi baru'); return; }
  } catch (_) { toast('Server tidak terjangkau'); return; }
  state.contextGeneration++;
  state.loadingSession = false;
  resetLive(true);
  await loadConfig();
  els.thread.innerHTML = '';
  state.activeSession = null;
  // Pilihan backend eksternal tidak ikut terbawa ke percakapan baru.
  state.selected.clear();
  renderBackends();
  setTitle('');
  renderDock();
  closePage();
  showEmpty(true);
  closeSidebarMobile();
  renderSessions();
};


/* ---------- halaman Pengaturan (tata letak Step-Code) ---------- */
const SETTINGS_SECTIONS = [
  ['umum', 'General'], ['model', 'Models'], ['tampilan', 'Appearance'], ['arsip', 'Archived chats'], ['migrasi', 'Data migration'],
  ['plugin', 'Plugins'], ['konektor', 'Connectors'], ['skills', 'Skills'], ['subagent', 'Subagents'], ['server', 'Servers'],
  ['statistik', 'Usage statistics'], ['paket', 'Paket & kuota'],
];
const SETTINGS_GROUPS = [
  ['', ['umum', 'model', 'tampilan', 'arsip', 'migrasi']],
  ['Extension management', ['plugin', 'konektor', 'skills', 'subagent', 'server']],
  ['Statistics', ['statistik', 'paket']],
];
const PERM_OPTS = [['ask', 'Ask', 'Konfirmasi tiap aksi yang mengubah'], ['approve', 'Approve for Me', 'Tool non-dasar disetujui otomatis'], ['full', 'Full Access', 'Akses penuh + semua tool otomatis']];
const SETTINGS_LABEL = Object.fromEntries(SETTINGS_SECTIONS);

function renderSettingsPage() {
  const sec = state.settingsSection || 'umum';
  els.pageTitle.textContent = 'Settings';
  els.pageSub.textContent = 'General · Extension management · Statistics';
  els.pageActions.innerHTML = '';
  const quick = document.createElement('button');
  quick.className = 'btn ghost sm'; quick.textContent = 'Pengaturan cepat';
  quick.onclick = () => openSettings();
  els.pageActions.appendChild(quick);
  const refresh = document.createElement('button');
  refresh.className = 'btn ghost sm'; refresh.textContent = 'Muat ulang';
  refresh.onclick = () => renderSettingsPage();
  els.pageActions.appendChild(refresh);

  els.pageBody.innerHTML = '';
  const shell = document.createElement('div');
  shell.className = 'settings-shell';
  const nav = document.createElement('nav');
  nav.className = 'settings-nav';
  nav.setAttribute('aria-label', 'Bagian pengaturan');
  for (const [gname, ids] of SETTINGS_GROUPS) {
    if (gname) {
      const gh = document.createElement('div');
      gh.className = 'settings-nav-head';
      gh.textContent = gname;
      nav.appendChild(gh);
    }
    for (const id of ids) {
      const b = document.createElement('button');
      b.type = 'button';
      b.className = 'settings-nav-btn' + (id === sec ? ' active' : '');
      b.textContent = SETTINGS_LABEL[id] || id;
      b.onclick = () => { state.settingsSection = id; renderSettingsPage(); };
      nav.appendChild(b);
    }
  }
  const panel = document.createElement('section');
  panel.className = 'settings-panel';
  shell.append(nav, panel);
  els.pageBody.appendChild(shell);

  const h = (txt) => { const el = document.createElement('h3'); el.className = 'settings-h'; el.textContent = txt; panel.appendChild(el); };
  const p = (txt) => { const el = document.createElement('p'); el.className = 'settings-note'; el.textContent = txt; panel.appendChild(el); };
  const row = (cls) => { const el = document.createElement('div'); el.className = cls || 'settings-actions'; panel.appendChild(el); return el; };
  const btn = (label, cls, fn) => { const b = document.createElement('button'); b.type = 'button'; b.className = 'btn ' + (cls || 'ghost'); b.textContent = label; b.onclick = fn; return b; };

  if (sec === 'umum') {
    const c = state.config || {};
    const form = document.createElement('div');
    form.className = 'settings-form';
    const field = (label, el) => {
      const w = document.createElement('label'); w.className = 'settings-field';
      const sp = document.createElement('span'); sp.textContent = label;
      w.append(sp, el); form.appendChild(w); return el;
    };
    const inp = (id, val, type, ph) => {
      const i = document.createElement('input'); i.id = id; i.type = type || 'text'; i.value = val === undefined || val === null ? '' : String(val);
      if (ph) i.placeholder = ph; return i;
    };
    h('General');
    const key = field('API key CFrouter (kosongkan bila tidak diganti)', inp('gsKey', '', 'password', c.has_key ? 'tersimpan ••••' : 'sk-…'));
    const base = field('Base URL', inp('gsBase', c.base_url, 'text', 'https://api.cfrouter.com/v1'));
    const model = field('Model default', inp('gsModel', c.model, 'text', 'agnes-3.0-flash'));
    const mt = field('Batas langkah per pesan (max_turns)', inp('gsMaxTurns', c.max_turns || 200, 'number'));
    const cl = field('Batas konteks (token)', inp('gsContextLimit', c.context_limit || 100000, 'number'));

    const permWrap = document.createElement('div');
    permWrap.className = 'settings-field';
    const pl = document.createElement('span'); pl.textContent = 'Mode izin (Shift+Tab di komposer)';
    const opts = document.createElement('div'); opts.className = 'settings-perm';
    const curPerm = permModeOf(c);
    for (const [v, label] of PERM_OPTS) {
      const lab = document.createElement('label'); lab.className = 'settings-radio';
      const r = document.createElement('input'); r.type = 'radio'; r.name = 'gsPerm'; r.value = v;
      r.checked = (curPerm === 'penuh' && v === 'full') || (curPerm === 'otomatis' && v === 'approve') || (curPerm === 'tanya' && v === 'ask');
      const sp = document.createElement('span'); sp.textContent = label;
      lab.append(r, sp); opts.appendChild(lab);
    }
    permWrap.append(pl, opts); form.appendChild(permWrap);

    const planLab = document.createElement('label'); planLab.className = 'settings-radio';
    const planCb = document.createElement('input'); planCb.type = 'checkbox'; planCb.id = 'gsPlan'; planCb.checked = !!state.planMode;
    const planSp = document.createElement('span'); planSp.textContent = 'Mode rencana (agent hanya membaca dan menyusun rencana)';
    planLab.append(planCb, planSp); form.appendChild(planLab);
    panel.appendChild(form);

    const actions = row();
    actions.appendChild(btn('Simpan', '', async () => {
      const chosen = (panel.querySelector('input[name=gsPerm]:checked') || {}).value || 'ask';
      const patch = {
        base_url: base.value.trim(),
        model: model.value.trim(),
      };
      if (key.value.trim()) patch.api_key = key.value.trim();
      const mtv = parseInt(mt.value, 10);
      if (Number.isFinite(mtv) && mtv >= 1 && mtv <= 1000) patch.max_turns = mtv;
      const clv = parseInt(cl.value, 10);
      if (Number.isFinite(clv) && clv >= 1000 && clv <= 10000000) patch.context_limit = clv;
      if (!(await setPermissionMode(chosen === 'full' ? 'full' : chosen === 'approve' ? 'approve' : 'ask'))) return;
      if (!(await saveConfig(patch))) return toast('Gagal menyimpan pengaturan');
      try {
        await fetch('/api/plan-mode', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ enabled: !!planCb.checked }) });
      } catch (_) {}
      await loadConfig();
      toast('Pengaturan tersimpan');
      renderSettingsPage();
    }));
    panel.appendChild(actions);
    return;
  }

  if (sec === 'model') {
    h('Models');
    p('Model default: ' + ((state.config && state.config.model) || '-'));
    if (!state.models.length) {
      p('Memuat daftar model…');
      loadModels(true).then(() => {
        if (state.page === 'settings' && (state.settingsSection || 'umum') === 'model') renderSettingsPage();
      }).catch((e) => {
        const n = document.createElement('p');
        n.className = 'settings-note';
        n.textContent = 'Gagal memuat daftar model: ' + ((e && e.message) || e);
        panel.appendChild(n);
      });
      return;
    }
    if (state.modelsError) {
      p('Gagal memuat daftar model: ' + state.modelsError);
      return;
    }
    const wrap = document.createElement('div'); wrap.className = 'settings-list';
    for (const id of state.models) {
      const b = document.createElement('button');
      b.type = 'button';
      b.className = 'settings-item' + (id === (state.config && state.config.model) ? ' active' : '');
      b.textContent = id;
      b.onclick = async () => {
        if (!(await saveConfig({ model: id }))) return toast('Gagal mengganti model');
        toast('Model → ' + id);
        renderSettingsPage();
      };
      wrap.appendChild(b);
    }
    panel.appendChild(wrap);
    return;
  }

  if (sec === 'tampilan') {
    h('Appearance');
    const f = document.createElement('div'); f.className = 'settings-form';
    const w = document.createElement('label'); w.className = 'settings-field';
    const sp = document.createElement('span'); sp.textContent = 'Tema';
    const sel = document.createElement('select');
    for (const [v, label] of [['system', 'Ikut sistem'], ['light', 'Terang'], ['dark', 'Gelap']]) {
      const o = document.createElement('option'); o.value = v; o.textContent = label; sel.appendChild(o);
    }
    try { sel.value = localStorage.getItem(THEME_KEY) || 'system'; } catch (_) { sel.value = 'system'; }
    sel.onchange = () => { try { localStorage.setItem(THEME_KEY, sel.value); } catch (_) {} applyTheme(sel.value); toast('Tema: ' + sel.options[sel.selectedIndex].text); };
    w.append(sp, sel); f.appendChild(w);
    panel.appendChild(f);
    return;
  }

  if (sec === 'arsip') {
    h('Archived chats');
    const arch = loadArchived();
    const entries = Object.entries(arch);
    if (!entries.length) { p('Belum ada chat diarsipkan. Pakai tombol ▤ pada daftar sesi untuk mengarsipkan.'); return; }
    const wrap = document.createElement('div'); wrap.className = 'settings-list';
    for (const [name, meta] of entries) {
      const r = document.createElement('div'); r.className = 'settings-row';
      const t = document.createElement('span'); t.className = 'settings-row-title'; t.textContent = (meta && meta.title) || name;
      const a = document.createElement('span'); a.className = 'settings-row-sub'; a.textContent = (meta && meta.at ? new Date(meta.at).toLocaleString() : '');
      const btns = document.createElement('div'); btns.className = 'settings-row-actions';
      btns.appendChild(btn('Pulihkan', 'ghost sm', () => restoreArchived(name)));
      btns.appendChild(btn('Hapus', 'ghost sm', async () => {
        const s = state.sessions.find((x) => x.name === name) || { name };
        deleteSession(s);
      }));
      r.append(t, a, btns);
      wrap.appendChild(r);
    }
    panel.appendChild(wrap);
    return;
  }

  if (sec === 'migrasi') {
    h('Data migration');
    p('Ekspor/impor pengaturan cfcode (tanpa API key), prompt tersimpan, dan daftar chat diarsipkan dalam satu file JSON.');
    const actions = row();
    const file = document.createElement('input');
    file.type = 'file'; file.accept = '.json,application/json'; file.className = 'hidden';
    file.onchange = async () => {
      const f = file.files && file.files[0];
      if (!f) return;
      try {
        const j = JSON.parse(await f.text());
        const cfg = (j && j.config) || {};
        const patch = {};
        for (const k of ['base_url', 'model', 'max_turns', 'context_limit', 'auto_approve', 'full_access']) {
          if (cfg[k] !== undefined) patch[k] = cfg[k];
        }
        if (Object.keys(patch).length && !(await saveConfig(patch))) throw new Error('gagal menyimpan konfigurasi');
        if (j && j.prompts && typeof j.prompts === 'object') savePrompts(j.prompts);
        if (j && j.archived && typeof j.archived === 'object') saveArchived(j.archived);
        renderSessions();
        toast('Data diimpor');
        renderSettingsPage();
      } catch (e) { toast('Gagal impor: ' + (e.message || e)); }
    };
    actions.appendChild(btn('Ekspor pengaturan', 'ghost', () => {
      const c = state.config || {};
      const data = {
        version: 1, exported_at: new Date().toISOString(),
        config: { base_url: c.base_url || '', model: c.model || '', max_turns: c.max_turns, context_limit: c.context_limit, auto_approve: !!c.auto_approve, full_access: !!c.full_access },
        prompts: loadPrompts(), archived: loadArchived(),
      };
      const blob = new Blob([JSON.stringify(data, null, 2)], { type: 'application/json' });
      const a = document.createElement('a');
      a.href = URL.createObjectURL(blob); a.download = 'cfcode-settings.json';
      document.body.appendChild(a); a.click(); a.remove();
      setTimeout(() => URL.revokeObjectURL(a.href), 2000);
      toast('Pengaturan diekspor');
    }));
    actions.appendChild(btn('Impor pengaturan', 'ghost', () => file.click()));
    actions.appendChild(file);
    return;
  }

  if (sec === 'plugin' || sec === 'konektor') {
    h(SETTINGS_LABEL[sec]);
    p(sec === 'plugin' ? 'Kelola plugin: aktif/nonaktif, tambah, atau buat plugin baru.' : 'Hubungkan bot Telegram, bot Discord, dan MCP server.');
    const actions = row();
    actions.appendChild(btn('Buka halaman ' + SETTINGS_LABEL[sec], 'ghost', () => openPage(sec)));
    if (sec === 'konektor') {
      actions.appendChild(btn('Impor MCP dari Claude/Codex', 'ghost', async () => {
        try {
          const r = await fetch('/api/connectors/import-mcp', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: '{}' });
          const j = await r.json().catch(() => ({}));
          if (!r.ok) return toast(j.error || 'Impor gagal');
          const imp = j.imported || [];
          toast(imp.length ? ('MCP diimpor: ' + imp.join(', ')) : ('Tidak ada MCP baru (ditemukan ' + (j.found || 0) + ')'));
        } catch (e) { toast('Impor gagal: ' + (e.message || e)); }
      }));
    }
    return;
  }

  if (sec === 'skills') {
    h('Skills');
    p('Skills berasal dari plugin aktif (folder .md di dalam plugin). Aktifkan/nonaktifkan lewat halaman Plugins.');
    const wrap = document.createElement('div'); wrap.className = 'settings-list';
    fetch('/api/plugins').then((r) => r.json()).then((j) => {
      if (state.page !== 'settings' || (state.settingsSection || 'umum') !== 'skills') return;
      wrap.innerHTML = '';
      const list = (j.plugins || []).filter((x) => x.skills > 0);
      if (!list.length) { const n = document.createElement('p'); n.className = 'settings-note'; n.textContent = 'Belum ada plugin dengan skill.'; wrap.appendChild(n); }
      for (const pl of list) {
        const r = document.createElement('div'); r.className = 'settings-row';
        const t = document.createElement('span'); t.className = 'settings-row-title'; t.textContent = pl.name;
        const sub = document.createElement('span'); sub.className = 'settings-row-sub'; sub.textContent = pl.skills + ' skill · ' + (pl.enabled ? 'aktif' : 'nonaktif');
        r.append(t, sub); wrap.appendChild(r);
      }
    }).catch(() => {});
    panel.appendChild(wrap);
    const actions = row();
    actions.appendChild(btn('Buka halaman Plugins', 'ghost', () => openPage('plugins')));
    return;
  }

  if (sec === 'subagent') {
    h('Subagents');
    p('Subagent bawaan cfcode (tool "subagent", dipakai otomatis saat Ultracode aktif atau saat agent mendelegasikan tugas) dan backend agent eksternal untuk fan-out paralel.');
    const builtin = document.createElement('div'); builtin.className = 'settings-list';
    for (const [nm, desc] of [
      ['scout', 'Telusuri kode dan rangkum temuan (read-only)'],
      ['planner', 'Susun rencana langkah konkret (read-only)'],
      ['worker', 'Kerjakan perubahan file sesuai instruksi'],
      ['reviewer', 'Tinjau perubahan/kode, cari bug dan risiko (read-only)'],
    ]) {
      const r = document.createElement('div'); r.className = 'settings-row';
      const t = document.createElement('span'); t.className = 'settings-row-title'; t.textContent = nm;
      const sub = document.createElement('span'); sub.className = 'settings-row-sub'; sub.textContent = desc;
      r.append(t, sub); builtin.appendChild(r);
    }
    panel.appendChild(builtin);
    const ultraRow = document.createElement('div'); ultraRow.className = 'settings-actions';
    const ultraBtn = document.createElement('button'); ultraBtn.type = 'button';
    ultraBtn.className = 'btn ' + (state.ultracode ? 'primary' : 'ghost'); ultraBtn.id = 'gsUltra';
    ultraBtn.textContent = state.ultracode ? 'Ultracode: aktif' : 'Ultracode: nonaktif';
    ultraBtn.onclick = async () => {
      const r = await fetch('/api/ultracode', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ enabled: !state.ultracode }) });
      const j = await r.json().catch(() => ({}));
      if (!r.ok) return toast(j.error || 'Gagal mengubah Ultracode');
      state.ultracode = !!j.enabled; renderUltraPill(); renderSettingsPage();
      toast(state.ultracode ? 'Ultracode aktif' : 'Ultracode nonaktif');
    };
    ultraRow.appendChild(ultraBtn); panel.appendChild(ultraRow);
    p('Backend agent eksternal (fan-out — pilih di menu + komposer saat mengirim pesan):');
    const wrap = document.createElement('div'); wrap.className = 'settings-list';
    wrap.textContent = 'Memuat subagent…';
    fetch('/api/backends').then((r) => r.json()).then((j) => {
      if (state.page !== 'settings' || (state.settingsSection || 'umum') !== 'subagent') return;
      wrap.innerHTML = '';
      const list = j.backends || [];
      if (!list.length) { const n = document.createElement('p'); n.className = 'settings-note'; n.textContent = 'Belum ada backend subagent yang terdeteksi.'; wrap.appendChild(n); }
      for (const b of list) {
        const r = document.createElement('div'); r.className = 'settings-row';
        const t = document.createElement('span'); t.className = 'settings-row-title'; t.textContent = b.label || b.name;
        const sub = document.createElement('span'); sub.className = 'settings-row-sub';
        sub.textContent = (b.note || '') + (b.available ? ' · tersedia' : (' · belum terpasang' + (b.install ? ' — ' + b.install : '')));
        r.append(t, sub); wrap.appendChild(r);
      }
    }).catch(() => { wrap.textContent = 'Gagal memuat daftar subagent'; });
    panel.appendChild(wrap);
    return;
  }

  if (sec === 'server') {
    h('Servers');
    p('Server MCP yang terdaftar lewat Connectors. Tool dari server muncul sebagai mcp_<server>_<tool> dan selalu butuh persetujuan.');
    const wrap = document.createElement('div'); wrap.className = 'settings-list';
    fetch('/api/connectors').then((r) => r.json()).then((j) => {
      if (state.page !== 'settings' || (state.settingsSection || 'umum') !== 'server') return;
      wrap.innerHTML = '';
      const list = (j.mcp && j.mcp.servers) || [];
      if (!list.length) { const n = document.createElement('p'); n.className = 'settings-note'; n.textContent = 'Belum ada server MCP terdaftar.'; wrap.appendChild(n); }
      for (const sv of list) {
        const r = document.createElement('div'); r.className = 'settings-row';
        const t = document.createElement('span'); t.className = 'settings-row-title'; t.textContent = sv.name || '(tanpa nama)';
        const sub = document.createElement('span'); sub.className = 'settings-row-sub'; sub.textContent = (sv.command || '') + ' ' + ((sv.args || []).join(' ') || '');
        r.append(t, sub); wrap.appendChild(r);
      }
    }).catch(() => {});
    panel.appendChild(wrap);
    const actions = row();
    actions.appendChild(btn('Buka halaman Connectors', 'ghost', () => openPage('connectors')));
    return;
  }

  if (sec === 'statistik') {
    h('Usage statistics');
    const box = document.createElement('div'); box.className = 'settings-stats';
    box.textContent = 'Memuat statistik…';
    panel.appendChild(box);
    fetch('/api/usage?fresh=1').then((r) => r.json()).then((u) => {
      if (state.page !== 'settings' || (state.settingsSection || 'umum') !== 'statistik') return;
      box.innerHTML = '';
      const add = (label, val) => {
        const r = document.createElement('div'); r.className = 'settings-stat';
        const b = document.createElement('b'); b.textContent = val;
        const sp = document.createElement('span'); sp.textContent = label;
        r.append(b, sp); box.appendChild(r);
      };
      if (!u || u.reason) { box.textContent = (u && u.reason) || 'Statistik tidak tersedia'; return; }
      add('Permintaan hari ini', String((u.today && u.today.requests) || 0));
      add('Token hari ini', fmtTokens((u.today && u.today.tokens) || 0));
      add('Biaya hari ini', u.today && u.today.cost !== undefined ? fmtUsd(u.today.cost) : '-');
      add('Permintaan 7 hari', String((u.last_7d && u.last_7d.requests) || 0));
      add('Token 7 hari', fmtTokens((u.last_7d && u.last_7d.tokens) || 0));
      add('Total permintaan', String(u.requests || 0));
      add('Total token', fmtTokens(u.tokens_total || 0));
      const models = Array.isArray(u.models) ? u.models.slice(0, 5) : [];
      for (const m of models) add('Model ' + (m.model || '-'), fmtInt(m.requests) + ' req · ' + fmtTokens(m.tokens_total || 0));
    }).catch(() => { box.textContent = 'Gagal memuat statistik pemakaian'; });
    return;
  }

  if (sec === 'paket') {
    h('Paket & kuota');
    p('Kuota dan paket akun CFrouter Anda tampil di modal Profil (tombol Profil di sidebar).');
    const actions = row();
    actions.appendChild(btn('Buka Profil & kuota', 'ghost', () => { const b = document.querySelector('#profileBtn'); if (b) b.click(); }));
    return;
  }
}

/* ---------- right panel: files & output ---------- */
function openPanel(tab) {
  els.rpanel.classList.remove('hidden');
  if (window.innerWidth <= 1080) els.scrim.classList.remove('hidden');
  switchTab(tab || state.rpTab);
}
function closePanel() {
  els.rpanel.classList.add('hidden');
  if (els.settings.classList.contains('hidden')) els.scrim.classList.add('hidden');
}
els.panelBtn.onclick = () => { if (els.plusPop) els.plusPop.classList.add('hidden'); if (els.rpanel.classList.contains('hidden')) openPanel('files'); else closePanel(); };
els.rpClose.onclick = closePanel;

function switchTab(tab) {
  state.rpTab = tab;
  $$('.rp-tab').forEach((b) => b.classList.toggle('active', b.dataset.tab === tab));
  els.rpFiles.classList.toggle('hidden', tab !== 'files');
  els.rpOutput.classList.toggle('hidden', tab !== 'output');
  if (els.rpGit) els.rpGit.classList.toggle('hidden', tab !== 'git');
  if (tab === 'files') loadFiles(state.rpPath);
  else if (tab === 'git') loadGit();
  else loadTerminals();
}

/* ---------- panel Git ---------- */
// Baris pertama error git saja — output `git commit` bisa puluhan baris dan
// dulu ditumpahkan utuh ke toast.
function gitErrText(t) {
  const s = String(t || '').trim();
  return s ? s.split('\n')[0].slice(0, 160) : '';
}
async function loadGit() {
  const box = els.rpGit;
  if (!box) return;
  const draft = state.gitMsg || '';
  box.innerHTML = '<div class="sessions-empty" style="padding:12px">Memuat status git…</div>';
  let j;
  try { j = await (await fetch('/api/git/status')).json(); } catch (_) { box.textContent = 'Gagal memuat status git'; return; }
  box.innerHTML = '';
  if (!j.available) {
    const n = document.createElement('div'); n.className = 'sessions-empty'; n.style.padding = '12px';
    n.textContent = 'Bukan repo git / git tidak ditemukan' + (j.error ? ': ' + j.error : '');
    box.appendChild(n);
    return;
  }
  const head = document.createElement('div'); head.className = 'git-head';
  head.textContent = (j.branch || 'detached') + ' · ' + (j.files || []).length + ' perubahan';
  box.appendChild(head);
  if (!(j.files || []).length) {
    const n = document.createElement('div'); n.className = 'sessions-empty'; n.style.padding = '12px';
    n.textContent = 'Working tree bersih.';
    box.appendChild(n);
  }
  for (const f of (j.files || [])) {
    const row = document.createElement('div'); row.className = 'git-row';
    const b = document.createElement('button'); b.className = 'rp-item'; b.style.flex = '1';
    const st = document.createElement('span'); st.className = 'git-st'; st.textContent = f.status || '?';
    const nm = document.createElement('span'); nm.textContent = f.path;
    b.append(st, nm);
    b.onclick = () => showGitDiff(f);
    row.appendChild(b);
    const sb = document.createElement('button'); sb.className = 'btn ghost sm';
    sb.textContent = f.staged ? 'Unstage' : 'Stage';
    sb.onclick = async () => {
      sb.disabled = true;
      try {
        const r = await fetch('/api/git/stage', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ path: f.path, unstage: !!f.staged }) });
        if (!r.ok) {
          const ej = await r.json().catch(() => ({}));
          toast(gitErrText(ej.error) || ('Gagal ' + (f.staged ? 'unstage' : 'stage') + ' ' + f.path));
          sb.disabled = false;
          return;
        }
        await loadGit();
      } catch (e) {
        toast('Gagal ' + (f.staged ? 'unstage' : 'stage') + ': ' + (e.message || e));
        sb.disabled = false;
      }
    };
    row.appendChild(sb);
    box.appendChild(row);
  }
  const form = document.createElement('div'); form.className = 'git-commit';
  const msg = document.createElement('input'); msg.placeholder = 'Pesan commit…'; msg.id = 'gitCommitMsg';
  // Draft disimpan di state: Stage/refresh tidak boleh menghapus ketikan user.
  msg.value = draft;
  msg.oninput = () => { state.gitMsg = msg.value; };
  const btn = document.createElement('button'); btn.className = 'btn sm'; btn.textContent = 'Commit';
  btn.onclick = async () => {
    if (state.gitCommitBusy) return;
    const text = msg.value.trim();
    if (!text) return toast('Isi pesan commit dulu');
    state.gitCommitBusy = true;
    btn.disabled = true;
    try {
      const r = await fetch('/api/git/commit', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ message: text }) });
      const cj = await r.json().catch(() => ({}));
      if (!r.ok) { toast(gitErrText(cj.error) || 'Commit gagal'); return; }
      toast('Commit dibuat');
      state.gitMsg = '';
      await loadGit();
    } catch (e) {
      toast('Commit gagal: ' + (e.message || e));
    } finally {
      state.gitCommitBusy = false;
      if (btn.isConnected) btn.disabled = false;
    }
  };
  form.append(msg, btn);
  box.appendChild(form);
}

async function showGitDiff(f) {
  const box = els.rpGit;
  box.innerHTML = '<div class="sessions-empty" style="padding:12px">Memuat diff…</div>';
  let j;
  try { j = await (await fetch('/api/git/diff?path=' + encodeURIComponent(f.path) + (f.staged ? '&staged=1' : ''))).json(); } catch (_) { box.textContent = 'Gagal memuat diff'; return; }
  box.innerHTML = '';
  const back = document.createElement('button'); back.className = 'rp-item';
  back.textContent = '← kembali';
  back.onclick = loadGit;
  box.appendChild(back);
  const title = document.createElement('div'); title.className = 'rp-path'; title.textContent = (f.status || '?') + ' ' + f.path;
  box.appendChild(title);
  const pre = document.createElement('pre'); pre.className = 'git-diff'; pre.textContent = j.diff || '(tidak ada diff)';
  box.appendChild(pre);
}
$$('.rp-tab').forEach((b) => { b.onclick = () => switchTab(b.dataset.tab); });

const iconDir = '<svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.8"><path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7z"/></svg>';
const iconFile = '<svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.8"><path d="M14 3v5h5"/><path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8l-5-5z"/></svg>';

async function loadFiles(path, confirmed) {
  els.rpPreview.classList.add('hidden');
  els.rpList.classList.remove('hidden');
  els.rpFiles.querySelectorAll('.rp-back').forEach((b) => b.remove());
  try {
    const q = 'path=' + encodeURIComponent(path || '') + (confirmed ? '&grant=' + encodeURIComponent(confirmed) : '');
    const j = await (await fetch('/api/files?' + q)).json();
    if (j.outside) {
      if (confirm('Folder di luar workspace. Tetap buka?\n' + (path || '.'))) {
        const g = await fetch('/api/file/read-grant', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ path: path || '.' }) });
        const gj = await g.json();
        if (g.ok && gj.grant) return loadFiles(path, gj.grant);
        toast(gj.error || 'Persetujuan gagal');
      }
      els.rpPath.textContent = 'Di luar workspace (dibatalkan)';
      return;
    }
    if (j.error) { els.rpPath.textContent = 'Kesalahan: ' + j.error; return; }
    state.rpPath = j.path || '';
    els.rpPath.textContent = '/' + (j.path || '');
    els.rpList.innerHTML = '';
    if (j.path) {
      const up = document.createElement('button');
      up.className = 'rp-item';
      up.innerHTML = iconDir + '<span>..</span>';
      up.onclick = () => loadFiles(parentPath(j.path));
      els.rpList.appendChild(up);
    }
    for (const e of (j.entries || [])) {
      const b = document.createElement('button');
      b.className = 'rp-item';
      b.innerHTML = (e.dir ? iconDir : iconFile) + `<span>${esc(e.name)}</span>` + (e.dir ? '' : `<span class="sz">${fmtSize(e.size)}</span>`);
      b.onclick = () => {
        if (e.dir) loadFiles(joinPath(j.path, e.name));
        else previewFile(joinPath(j.path, e.name));
      };
      els.rpList.appendChild(b);
    }
    if (!(j.entries || []).length) els.rpList.innerHTML += '<div class="sessions-empty">Folder kosong.</div>';
  } catch (e) { els.rpPath.textContent = 'Gagal memuat: ' + e.message; }
}

async function previewFile(path, confirmed) {
  try {
    const q = 'path=' + encodeURIComponent(path) + (confirmed ? '&grant=' + encodeURIComponent(confirmed) : '');
    const j = await (await fetch('/api/file?' + q)).json();
    if (j.outside) {
      if (confirm('File di luar workspace. Tetap buka?\n' + path)) {
        const g = await fetch('/api/file/read-grant', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ path }) });
        const gj = await g.json();
        if (g.ok && gj.grant) return previewFile(path, gj.grant);
        toast(gj.error || 'Persetujuan gagal');
      }
      return toast('Dibatalkan');
    }
    if (j.error) return toast(j.error);
    els.rpList.classList.add('hidden');
    els.rpPreview.classList.remove('hidden');
    els.rpPath.textContent = '/' + j.path;
    els.rpPreview.textContent = j.content;
    // bersihkan tombol kembali lama supaya tidak menumpuk
    els.rpFiles.querySelectorAll('.rp-back').forEach((b) => b.remove());
    const back = document.createElement('button');
    back.className = 'rp-back';
    back.textContent = '← kembali';
    back.onclick = () => loadFiles(state.rpPath);
    els.rpPreview.before(back);
  } catch (e) { toast('Gagal membuka file: ' + e.message); }
}

async function loadTerminals() {
  try {
    const j = await (await fetch('/api/terminals')).json();
    els.rpOutput.innerHTML = '';
    const list = (j.entries || []).slice().reverse();
    if (!list.length) { els.rpOutput.innerHTML = '<div class="sessions-empty" style="padding:12px">Belum ada perintah yang dijalankan.</div>'; return; }
    for (const t of list) {
      const d = document.createElement('div');
      d.className = 'term';
      d.innerHTML = `<div class="term-cmd">$ ${esc(t.cmd || 'command')}</div><div class="term-out">${esc(t.output || '')}</div>`;
      els.rpOutput.appendChild(d);
    }
  } catch (_) {}
}

/* ---------- lampiran gambar (vision) ---------- */
function renderAttachments() {
  if (!els.attachRow) return;
  els.attachRow.innerHTML = '';
  const list = state.attachments || [];
  els.attachRow.classList.toggle('hidden', !list.length);
  list.forEach((im, idx) => {
    const chip = document.createElement('span'); chip.className = 'attach-chip';
    const img = document.createElement('img'); img.alt = im.name || 'gambar';
    img.src = '/api/upload/file?path=' + encodeURIComponent(im.path);
    const nm = document.createElement('span'); nm.textContent = im.name || im.path;
    const x = document.createElement('button'); x.type = 'button'; x.className = 'attach-x'; x.textContent = '✕'; x.title = 'Hapus lampiran';
    x.onclick = () => { state.attachments.splice(idx, 1); renderAttachments(); };
    chip.append(img, nm, x); els.attachRow.appendChild(chip);
  });
}
// Gambar HP/screenshot sering >2 MB → base64 ~1.5x lipat dan bisa melewati
// batas body gateway (mis. 2 MiB). Perkecil ke sisi terpanjang 1568 px (JPEG).
async function prepareImageFile(file) {
  try {
    if (!/^image\/(png|jpeg|webp)$/.test(file.type || '')) return file; // GIF: biarkan (bisa animasi)
    // CSP img-src hanya 'self' data: → blob: diblokir; pakai data URL.
    const dataUrl = await new Promise((res, rej) => { const fr = new FileReader(); fr.onload = () => res(String(fr.result || '')); fr.onerror = () => rej(new Error('baca gagal')); fr.readAsDataURL(file); });
    const imgEl = await new Promise((res, rej) => { const im = new Image(); im.onload = () => res(im); im.onerror = () => rej(new Error('decode gagal')); im.src = dataUrl; });
    const w = imgEl.naturalWidth || imgEl.width, h = imgEl.naturalHeight || imgEl.height;
    const maxSide = 1568;
    const tooBig = Math.max(w, h) > maxSide;
    if (!tooBig && file.size <= 1200 * 1024) return file;
    const scale = Math.min(1, maxSide / Math.max(1, Math.max(w, h)));
    const cw = Math.max(1, Math.round(w * scale)), ch = Math.max(1, Math.round(h * scale));
    const cv = document.createElement('canvas'); cv.width = cw; cv.height = ch;
    const c2 = cv.getContext('2d');
    c2.fillStyle = '#ffffff'; c2.fillRect(0, 0, cw, ch);
    c2.drawImage(imgEl, 0, 0, cw, ch);
    const blob = await new Promise((res) => cv.toBlob((b) => res(b), 'image/jpeg', 0.85));
    if (!blob) return file;
    if (blob.size < file.size || tooBig) {
      const nm = (file.name || 'gambar').replace(/\.[a-z0-9]+$/i, '') + '.jpg';
      try { return new File([blob], nm, { type: 'image/jpeg' }); } catch (_) { blob.name = nm; return blob; }
    }
  } catch (_) {}
  return file;
}
async function uploadImageFile(file) {
  if (!file) return;
  if ((state.attachments || []).length >= 4) { toast('Maksimal 4 gambar per pesan'); return; }
  if (!/^image\/(png|jpeg|webp|gif)$/.test(file.type || '')) { toast('Hanya PNG/JPG/WEBP/GIF'); return; }
  file = await prepareImageFile(file);
  const b64 = await new Promise((resolve, reject) => {
    const fr = new FileReader();
    fr.onload = () => resolve(String(fr.result || '').replace(/^data:[^,]*,/, ''));
    fr.onerror = () => reject(new Error('gagal membaca file'));
    fr.readAsDataURL(file);
  });
  try {
    const r = await fetch('/api/upload', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ name: file.name || 'gambar.png', data_base64: b64 }) });
    const j = await r.json().catch(() => ({}));
    if (!r.ok) throw new Error(j.error || ('HTTP ' + r.status));
    state.attachments.push({ path: j.path, name: j.name || file.name, mime: j.mime, size: j.size });
    renderAttachments();
    toast('Gambar dilampirkan: ' + (j.name || file.name || j.path));
  } catch (e) { toast('Gagal melampirkan gambar: ' + (e.message || e)); }
}
if (els.imageInput) els.imageInput.addEventListener('change', async () => {
  const files = Array.from(els.imageInput.files || []);
  for (const f of files) await uploadImageFile(f);
  els.imageInput.value = '';
});
if ($('#attachBtn')) $('#attachBtn').onclick = () => { if (els.plusPop) els.plusPop.classList.add('hidden'); if (els.imageInput) els.imageInput.click(); };
if (els.input) els.input.addEventListener('paste', async (e) => {
  const items = Array.from((e.clipboardData && e.clipboardData.items) || []);
  const imgs = items.filter((it) => it.kind === 'file' && /^image\//.test(it.type || '')).map((it) => it.getAsFile()).filter(Boolean);
  if (!imgs.length) return;
  e.preventDefault();
  for (const f of imgs) await uploadImageFile(f);
});
if ($('#center')) {
  $('#center').addEventListener('dragover', (e) => { if (e.dataTransfer && Array.from(e.dataTransfer.types || []).includes('Files')) e.preventDefault(); });
  $('#center').addEventListener('drop', async (e) => {
    const files = Array.from((e.dataTransfer && e.dataTransfer.files) || []).filter((f) => /^image\//.test(f.type || ''));
    if (!files.length) return;
    e.preventDefault();
    for (const f of files) await uploadImageFile(f);
  });
}

/* ---------- Ultracode (orkestrasi multi-agent) ---------- */
function renderUltraPill() {
  if (!els.ultraPill) return;
  els.ultraPill.classList.toggle('active', !!state.ultracode);
  els.ultraPill.setAttribute('aria-pressed', state.ultracode ? 'true' : 'false');
  els.ultraPill.title = state.ultracode
    ? 'Ultracode AKTIF — agent boleh memakai subagent paralel. Klik untuk mematikan.'
    : 'Ultracode: orkestrasi multi-agent dengan subagent paralel';
}
if (els.ultraPill) els.ultraPill.onclick = async () => {
  try {
    const r = await fetch('/api/ultracode', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ enabled: !state.ultracode }) });
    const j = await r.json().catch(() => ({}));
    if (!r.ok) throw new Error(j.error || ('HTTP ' + r.status));
    state.ultracode = !!j.enabled;
    renderUltraPill();
    toast(state.ultracode ? 'Ultracode aktif — orkestrasi multi-agent dengan subagent paralel' : 'Ultracode nonaktif');
  } catch (e) { toast('Gagal mengubah Ultracode: ' + (e.message || e)); }
};

/* ---------- Checkpoint sesi: /undo, /checkpoints, /restore ---------- */
async function restoreCheckpoint(id, restoreFiles) {
  try {
    const r = await fetch('/api/checkpoints/restore', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ id: id || '', restore_files: !!restoreFiles }) });
    const j = await r.json().catch(() => ({}));
    if (!r.ok) throw new Error(j.error || ('HTTP ' + r.status));
    toast('Dipulihkan ke checkpoint: ' + (j.label || j.restored) + ' · ' + (j.messages || 0) + ' pesan' + (j.files && j.files.length ? ' · ' + j.files.length + ' file' : ''));
    // muat ulang percakapan dari sesi aktif
    if (state.activeSession) await openSession(state.activeSession);
    await loadConfig();
    return j;
  } catch (e) { toast('Gagal memulihkan checkpoint: ' + (e.message || e)); return null; }
}
if (els.undoPill) els.undoPill.onclick = async () => {
  if (state.busy) { toast('Masih ada permintaan berjalan — tunggu selesai'); return; }
  const r = await fetch('/api/checkpoints');
  const j = await r.json().catch(() => ({}));
  const list = j.checkpoints || [];
  if (!list.length) { toast('Belum ada checkpoint untuk sesi ini'); return; }
  const last = list[list.length - 1];
  const files = last.files && last.files.length ? ('\nFile yang bisa ikut dipulihkan: ' + last.files.join(', ')) : '';
  const withFiles = last.files && last.files.length ? confirm('Pulihkan ke sebelum: "' + (last.label || last.id) + '" termasuk ' + last.files.length + ' file?' + files) : false;
  await restoreCheckpoint(last.id, withFiles);
};

/* ---------- composer ---------- */
function autoGrow() {
  els.input.style.height = 'auto';
  // Tinggi minimum 52px untuk kotak input komposer.
  els.input.style.height = Math.min(Math.max(els.input.scrollHeight, 52), 160) + 'px';
}
els.input.addEventListener('input', () => { autoGrow(); checkMention(); });
els.input.addEventListener('keydown', (e) => {
  if (state.mention && state.mention.items && state.mention.items.length) {
    const mm = state.mention;
    if (e.key === 'ArrowDown') { e.preventDefault(); mm.index = (mm.index + 1) % mm.items.length; renderMention(); return; }
    if (e.key === 'ArrowUp') { e.preventDefault(); mm.index = (mm.index - 1 + mm.items.length) % mm.items.length; renderMention(); return; }
    if (e.key === 'Tab' || e.key === 'Enter') { e.preventDefault(); pickMention(mm.items[mm.index] || mm.items[0]); return; }
    if (e.key === 'Escape') { e.preventDefault(); hideMention(); return; }
  }
  if (e.key === 'Tab' && e.shiftKey) { e.preventDefault(); cyclePermMode(); return; }
  if (e.key === 'Enter' && !e.shiftKey) { e.preventDefault(); send(els.input.value); }
});
els.send.onclick = () => (state.busy ? abortTurn() : send(els.input.value));

document.addEventListener('keydown', (e) => {
  if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k') { e.preventDefault(); $('#newChat').click(); }
  if (e.key === 'Escape') {
    if (!$('#profileModal').classList.contains('hidden')) { closeProfile(); return; }
    if (!els.settings.classList.contains('hidden')) { closeSettings(); return; }
    if (state.page) { closePage(); return; }
  }
});

/* ---------- copy code ---------- */
document.addEventListener('click', async (e) => {
  const btn = e.target.closest('.code-copy');
  if (!btn) return;
  const pre = btn.closest('.code').querySelector('pre');
  try {
    await navigator.clipboard.writeText(pre.textContent);
    btn.textContent = 'Tersalin';
    setTimeout(() => (btn.textContent = 'Salin'), 1500);
  } catch (_) { toast('Papan klip tidak tersedia'); }
});

/* ---------- plugins ---------- */
async function loadPlugins() {
  try {
    const response = await fetch('/api/plugins');
    if (!response.ok) throw new Error(`HTTP ${response.status}`);
    const j = await response.json();
    state.plugins = j.plugins || [];
    state.pluginCommands = j.commands || [];
    state.pluginCommandMap = j.commandMap || {};
    renderPlugins(j.dir || '');
  } catch (_) { state.plugins = []; }
}

function renderPlugins(dir) {
  const list = $('#pluginList');
  if (!list) return;
  const dirEl = $('#pluginDir');
  if (dirEl) dirEl.textContent = dir;
  list.innerHTML = '';
  if (!state.plugins.length) {
    list.innerHTML = '<div class="muted small">Belum ada plugin di ' + esc(dir) + '</div>';
    return;
  }
  for (const p of state.plugins) {
    const row = document.createElement('label');
    row.className = 'plugin-row';
    row.innerHTML = `<input type="checkbox"><span class="p-info"><b></b><small></small></span><span class="p-meta"></span>`;
    const cb = row.querySelector('input');
    cb.checked = !!p.enabled;
    cb.disabled = !!p.error;
    cb.onchange = async () => {
      const r = await fetch('/api/plugins/toggle', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ name: p.folder || p.name, enabled: cb.checked }),
      });
      if (!r.ok) toast('Gagal mengubah status plugin');
      await loadPlugins();
    };
    row.querySelector('b').textContent = p.name + (p.version ? ' v' + p.version : '');
    row.querySelector('small').textContent = p.error || p.description || '';
    row.querySelector('.p-meta').textContent = [p.commands ? p.commands + ' cmd' : '', p.skills ? p.skills + ' skill' : '', p.tools ? p.tools + ' tool' : ''].filter(Boolean).join(' · ');
    list.appendChild(row);
  }
}

/* ---------- backends ---------- */
async function loadBackends() {
  try {
    const response = await fetch('/api/backends');
    if (!response.ok) throw new Error(`HTTP ${response.status}`);
    const j = await response.json();
    state.backends = j.backends || [];
  } catch (_) { state.backends = []; }
  renderBackends();
}

function renderBackends() {
  const row = $('#backendRow');
  if (!row) return;
  row.innerHTML = '';
  for (const b of state.backends) {
    const chip = document.createElement('button');
    const on = state.selected.has(b.name);
    chip.className = 'backend-chip' + (on ? ' on' : '') + (b.available ? '' : ' off');
    chip.title = b.available ? (b.path || b.note) + (b.version ? ' · ' + b.version : '') : 'Belum terpasang. Cara memasang: ' + b.install;
    chip.innerHTML = '<span class="dot"></span><span></span>';
    chip.querySelector('span:last-child').textContent = b.label;
    chip.disabled = !b.available;
    chip.onclick = () => {
      if (state.selected.has(b.name)) state.selected.delete(b.name); else state.selected.add(b.name);
      renderBackends();
    };
    row.appendChild(chip);
  }
  if (state.backends.length) {
    // Penanda mode, BUKAN tombol: saat backend eksternal dipilih, agent cfcode
    // internal tidak dijalankan (hanya backend terpilih yang menjalankan prompt).
    const hint = document.createElement('span');
    hint.className = 'backend-hint';
    hint.textContent = state.selected.size ? 'hanya eksternal' : 'cfcode';
    hint.title = state.selected.size
      ? 'Hanya backend eksternal yang dipilih yang menjalankan prompt ini — agent cfcode tidak ikut.'
      : 'Agent cfcode (bawaan) yang menjalankan prompt.';
    row.appendChild(hint);
  }
}


/* ---------- halaman panel (Plugin / Tugas otomatis) ---------- */
const AUTOMATION_TEMPLATES = [
  { name: 'Ringkasan harian', description: 'Perubahan terbaru di workspace dan hal yang perlu ditindaklanjuti, beserta prioritas hari ini.', schedule: 'Hari kerja pukul 09:00', key: 'weekdays@09:00',
    prompt: 'Tinjau perubahan terbaru di workspace ini, daftar hal yang perlu ditindaklanjuti, dan jelaskan apa yang harus dikerjakan pertama hari ini.' },
  { name: 'Tinjauan mingguan', description: 'Hasil kerja di workspace minggu ini, termasuk hal yang belum selesai dan prioritas minggu depan.', schedule: 'Jumat pukul 16:00', key: 'fri@16:00',
    prompt: 'Tinjau pekerjaan saya di workspace ini minggu ini: ringkas kemajuannya, daftar hal yang belum selesai, dan sebutkan apa yang harus dikerjakan pertama minggu depan.' },
  { name: 'Pemindaian issue', description: 'Klasifikasikan issue baru menjadi bug, permintaan, dan pertanyaan; tandai duplikat dan yang perlu dibalas.', schedule: 'Hari kerja pukul 10:00', key: 'weekdays@10:00',
    prompt: 'Pindai issue yang terbuka di workspace ini, klasifikasikan menjadi bug, permintaan, dan pertanyaan, tandai duplikat, dan sorot yang perlu dibalas.' },
  { name: 'Cek kompatibilitas plugin', description: 'Saat versi cfcode baru dirilis, periksa apakah plugin terpasang dan buatan sendiri perlu diubah.', schedule: 'Harian pukul 10:00', key: 'daily@10:00',
    prompt: 'Periksa apakah plugin cfcode yang terpasang dan buatan sendiri di lingkungan ini masih mengikuti format plugin terbaru dan catat apa yang perlu diperbarui.' },
  { name: 'Pantau topik dan paper', description: 'Cari berita dan paper arXiv terbaru untuk topik pilihan dan rangkum poin utamanya.', schedule: 'Harian pukul 09:00', key: 'daily@09:00',
    prompt: 'Cari di web berita dan paper arXiv terbaru untuk topik yang relevan dengan workspace ini, lalu rangkum poin utamanya beserta tautannya.' },
  { name: 'Bersihkan branch dan worktree', description: 'Daftar branch dan worktree lokal yang pull request-nya sudah merge atau ditutup, lalu hapus setelah konfirmasi.', schedule: 'Jumat pukul 17:00', key: 'fri@17:00',
    prompt: 'Daftar branch dan worktree git lokal yang pull request-nya sudah merge atau ditutup, lalu sarankan mana yang bisa dihapus.' },
  { name: 'Audit keamanan berkala', description: 'Periksa perubahan terbaru untuk risiko keamanan: input tidak tepercaya, path traversal, kebocoran rahasia.', schedule: 'Harian pukul 07:30', key: 'daily@07:30',
    prompt: 'Audit perubahan terbaru di workspace ini untuk risiko keamanan (input tidak tepercaya, path traversal, kebocoran rahasia), lalu laporkan temuan per file beserta saran perbaikannya.' },
  { name: 'Cek dependensi dan build', description: 'Periksa dependensi yang usang atau bermasalah dan pastikan build serta test masih lulus.', schedule: 'Minggu pukul 20:00', key: 'sun@20:00',
    prompt: 'Periksa dependensi yang usang atau bermasalah di workspace ini, lalu jalankan build dan test untuk memastikan semuanya masih lulus. Laporkan hasilnya.' },
];
const AUTO_SCHEDULES = [
  ['daily@07:30', 'Harian pukul 07:30'], ['daily@09:00', 'Harian pukul 09:00'], ['daily@10:00', 'Harian pukul 10:00'],
  ['weekdays@09:00', 'Hari kerja pukul 09:00'], ['weekdays@10:00', 'Hari kerja pukul 10:00'],
  ['fri@16:00', 'Jumat pukul 16:00'], ['fri@17:00', 'Jumat pukul 17:00'], ['sun@20:00', 'Minggu pukul 20:00'],
];

function openPage(kind) {
  state.page = kind;
  els.center.classList.add('page-mode');
  els.pageView.classList.remove('hidden');
  renderPage();
}
function closePage() {
  state.page = null;
  els.pageView.classList.add('hidden');
  els.center.classList.remove('page-mode');
}
function renderPage() {
  if (state.page === 'plugins') renderPluginsPage();
  else if (state.page === 'automations') renderAutomationsPage();
  else if (state.page === 'connectors') renderConnectorsPage();
  else if (state.page === 'settings') renderSettingsPage();
}

function pluginRow(p) {
  const row = document.createElement('label');
  row.className = 'page-row plugin-row-p';
  row.innerHTML = `<input type="checkbox"><span class="pr-info"><span class="pr-name"></span><span class="pr-desc"></span></span><span class="p-meta"></span>`;
  const cb = row.querySelector('input');
  cb.checked = !!p.enabled;
  cb.disabled = !!p.error;
  cb.onchange = async () => {
    const r = await fetch('/api/plugins/toggle', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ name: p.folder || p.name, enabled: cb.checked }),
    });
    if (!r.ok) toast('Gagal mengubah status plugin');
    await loadPlugins();
    renderPage();
  };
  row.querySelector('.pr-name').textContent = p.name + (p.version ? ' v' + p.version : '');
  row.querySelector('.pr-desc').textContent = p.error || p.description || '';
  row.querySelector('.p-meta').textContent = [p.commands ? p.commands + ' cmd' : '', p.skills ? p.skills + ' skill' : '', p.tools ? p.tools + ' tool' : ''].filter(Boolean).join(' · ');
  return row;
}

function renderPluginsPage() {
  els.pageTitle.textContent = 'Plugin';
  els.pageSub.textContent = 'Pasang, aktifkan, dan atur plugin';
  els.pageActions.innerHTML = '';
  const refresh = document.createElement('button');
  refresh.className = 'btn ghost sm'; refresh.textContent = 'Muat ulang';
  refresh.onclick = async () => { await loadPlugins(); renderPluginsPage(); };
  els.pageActions.appendChild(refresh);
  const wrap = document.createElement('div'); wrap.className = 'menu-wrap';
  const add = document.createElement('button'); add.className = 'btn ghost sm'; add.textContent = 'Tambah plugin';
  const menu = document.createElement('div'); menu.className = 'pop-menu hidden';
  const b1 = document.createElement('button'); b1.className = 'pop-item'; b1.textContent = 'Jelajahi plugin lain';
  b1.onclick = () => { menu.classList.add('hidden'); openPage('plugins'); window.open('https://github.com/cfrouter/cfcode/blob/main/docs/plugins.md', '_blank', 'noopener'); };
  const b2 = document.createElement('button'); b2.className = 'pop-item'; b2.textContent = 'Buat plugin Anda';
  const nameInput = document.createElement('input');
  nameInput.type = 'text'; nameInput.placeholder = 'Nama plugin (opsional, contoh: lint)';
  nameInput.style.cssText = 'width:100%;margin:6px 8px;padding:6px 8px;font-size:12px;background:transparent;border:1px solid var(--border-l2,rgba(0,0,0,.14));border-radius:8px;color:inherit;';
  nameInput.onkeydown = (e) => { if (e.key === 'Enter') { e.preventDefault(); createPluginScaffold(nameInput.value); menu.classList.add('hidden'); } };
  b2.onclick = async () => { menu.classList.add('hidden'); await createPluginScaffold(nameInput.value); };
  menu.append(b1, nameInput, b2);
  add.onclick = (e) => { e.stopPropagation(); menu.classList.toggle('hidden'); };
  wrap.append(add, menu);
  els.pageActions.appendChild(wrap);

  els.pageBody.innerHTML = '';
  const sec = document.createElement('div'); sec.className = 'page-section-label'; sec.textContent = 'Plugin terpasang';
  els.pageBody.appendChild(sec);
  const list = document.createElement('div'); list.className = 'page-card-list';
  if (!state.plugins.length) list.innerHTML = '<div class="page-empty">Belum ada plugin terpasang</div>';
  for (const p of state.plugins) list.appendChild(pluginRow(p));
  els.pageBody.appendChild(list);
  const dir = document.createElement('p');
  dir.className = 'muted small page-note';
  dir.textContent = 'Folder plugin: ~/.cfcode/plugins · perubahan dimuat otomatis';
  els.pageBody.appendChild(dir);
}

async function createPluginScaffold(name) {
  try {
    const r = await fetch('/api/plugins/scaffold', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(name ? { name: name } : {}) });
    const j = await r.json();
    if (!r.ok) return toast(j.error || 'Gagal membuat plugin');
    toast('Plugin "' + j.name + '" dibuat: plugin.json + gaya.md + echo.py + README.md');
    await loadPlugins();
    if (state.page === 'plugins') renderPluginsPage();
  } catch (_) { toast('Server tidak terjangkau'); }
}

async function loadAutomations() {
  try {
    const response = await fetch('/api/automations');
    if (!response.ok) throw new Error(`HTTP ${response.status}`);
    const j = await response.json();
    state.automations = j.tasks || [];
    state.automationsError = '';
    return true;
  } catch (error) {
    state.automationsError = error && error.message ? error.message : 'kesalahan tidak diketahui';
    return false;
  }
}

function automationMatches(t, tab) {
  if (tab === 'all') return true;
  if (tab === 'ended') return !!t.ended;
  if (tab === 'paused') return !t.ended && !t.enabled;
  return !t.ended && !!t.enabled;
}

async function renderAutomationsPage() {
  if (state.page !== 'automations') return;
  els.pageTitle.textContent = 'Tugas otomatis';
  els.pageSub.textContent = 'Prompt agent yang dijalankan sesuai jadwal selama cfcode web aktif';
  els.pageActions.innerHTML = '';
  const newBtn = document.createElement('button');
  newBtn.className = 'btn ghost sm'; newBtn.textContent = 'Tugas baru';
  newBtn.onclick = () => { state.autoDraft = { name: '', prompt: '', key: 'daily@09:00' }; renderAutomationsPage(); };
  els.pageActions.appendChild(newBtn);

  await loadAutomations();
  if (state.page !== 'automations') return; // user pindah halaman saat fetch
  els.pageBody.innerHTML = '';
  if (state.automationsError) {
    const error = document.createElement('div');
    error.className = 'page-error';
    error.setAttribute('role', 'alert');
    error.textContent = 'Gagal memuat tugas otomatis: ' + state.automationsError;
    const retry = document.createElement('button');
    retry.className = 'btn ghost sm';
    retry.textContent = 'Coba lagi';
    retry.onclick = () => renderAutomationsPage();
    error.appendChild(retry);
    els.pageBody.appendChild(error);
    return;
  }
  const tabs = document.createElement('div'); tabs.className = 'tabs';
  for (const [k, label] of [['enabled', 'Aktif'], ['paused', 'Dijeda'], ['ended', 'Selesai'], ['all', 'Semua']]) {
    const b = document.createElement('button');
    b.className = 'tab' + (state.autoTab === k ? ' active' : '');
    b.textContent = label;
    b.onclick = () => { state.autoTab = k; renderAutomationsPage(); };
    tabs.appendChild(b);
  }
  els.pageBody.appendChild(tabs);

  if (state.autoDraft) els.pageBody.appendChild(automationEditor());

  const list = state.automations.filter((t) => automationMatches(t, state.autoTab));
  if (!list.length) {
    const e = document.createElement('div'); e.className = 'page-empty';
    e.textContent = state.autoTab === 'enabled' ? 'Belum ada tugas otomatis yang aktif' : 'Belum ada tugas otomatis';
    els.pageBody.appendChild(e);
  }
  const cards = document.createElement('div'); cards.className = 'page-card-list';
  cards.appendChild(newTaskCard());
  for (const t of list) cards.appendChild(automationRow(t));
  els.pageBody.appendChild(cards);

  const sec = document.createElement('div'); sec.className = 'page-section-label'; sec.textContent = 'Rekomendasi';
  els.pageBody.appendChild(sec);
  const grid = document.createElement('div'); grid.className = 'page-grid';
  for (const tpl of AUTOMATION_TEMPLATES) {
    const c = document.createElement('button'); c.className = 'tpl-card';
    c.innerHTML = `<span class="tpl-name"></span><span class="tpl-desc"></span><span class="tpl-sched"></span>`;
    c.querySelector('.tpl-name').textContent = tpl.name;
    c.querySelector('.tpl-desc').textContent = tpl.description;
    c.querySelector('.tpl-sched').textContent = tpl.schedule;
    c.onclick = () => { state.autoDraft = { name: tpl.name, prompt: tpl.prompt, key: tpl.key }; renderAutomationsPage(); };
    grid.appendChild(c);
  }
  els.pageBody.appendChild(grid);
}

function newTaskCard() {
  const c = document.createElement('button');
  c.className = 'page-row new-task-card';
  c.innerHTML = `<span class="pr-info"><span class="pr-name">Tugas otomatis baru</span></span>`;
  c.onclick = () => { state.autoDraft = { name: '', prompt: '', key: 'daily@09:00' }; renderAutomationsPage(); };
  return c;
}

function automationEditor() {
  const d = state.autoDraft;
  const card = document.createElement('div'); card.className = 'editor-card';
  const name = document.createElement('input'); name.placeholder = 'Nama tugas'; name.value = d.name || '';
  const prompt = document.createElement('textarea'); prompt.rows = 3; prompt.placeholder = 'Prompt yang dijalankan agent saat jadwal tiba'; prompt.value = d.prompt || '';
  const sel = document.createElement('select');
  let found = false;
  for (const [k, label] of AUTO_SCHEDULES) {
    const o = document.createElement('option'); o.value = k; o.textContent = label;
    if (k === d.key) { o.selected = true; found = true; }
    sel.appendChild(o);
  }
  if (!found) { const o = document.createElement('option'); o.value = d.key; o.textContent = d.key; o.selected = true; sel.appendChild(o); }
  const allowMutations = document.createElement('label');
  allowMutations.className = 'check-row';
  const allowMutationsInput = document.createElement('input');
  allowMutationsInput.type = 'checkbox';
  allowMutationsInput.checked = !!d.allowMutations;
  const allowMutationsText = document.createElement('span');
  allowMutationsText.textContent = 'Izinkan tugas ini menulis file dan menjalankan perintah (hanya untuk prompt tepercaya)';
  allowMutations.append(allowMutationsInput, allowMutationsText);
  const row = document.createElement('div'); row.className = 'editor-row';
  const save = document.createElement('button'); save.className = 'btn primary sm'; save.textContent = 'Simpan';
  const cancel = document.createElement('button'); cancel.className = 'btn ghost sm'; cancel.textContent = 'Batal';
  save.onclick = async () => {
    const label = (AUTO_SCHEDULES.find(([k]) => k === sel.value) || [sel.value, sel.value])[1];
    try {
      const r = await fetch('/api/automations', {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ name: name.value.trim(), prompt: prompt.value.trim(), schedule_key: sel.value, schedule_label: label, allow_mutations: allowMutationsInput.checked }),
      });
      const j = await r.json().catch(() => ({}));
      if (!r.ok) return toast(j.error || 'Gagal menyimpan tugas');
      state.autoDraft = null;
      state.autoTab = 'enabled';
      toast('Tugas otomatis tersimpan');
      renderAutomationsPage();
    } catch (_) { toast('Server tidak terjangkau'); }
  };
  cancel.onclick = () => { state.autoDraft = null; renderAutomationsPage(); };
  row.append(save, cancel);
  card.append(name, prompt, sel, allowMutations, row);
  return card;
}

function automationRow(t) {
  const row = document.createElement('div'); row.className = 'page-row';
  row.innerHTML = `<span class="pr-info"><span class="pr-name"></span><span class="pr-desc"></span></span><span class="auto-sched"></span><span class="auto-actions"></span>`;
  row.querySelector('.pr-name').textContent = t.name;
  row.querySelector('.pr-desc').textContent = (t.last_status ? ('terakhir: ' + t.last_status + ' · ') : '') + (t.prompt || '').slice(0, 120);
  row.querySelector('.auto-sched').textContent = t.schedule_label || t.schedule_key;
  const acts = row.querySelector('.auto-actions');
  const mk = (label, fn) => { const b = document.createElement('button'); b.className = 'btn ghost sm'; b.textContent = label; b.onclick = fn; return b; };
  if (t.allow_mutations) {
    acts.appendChild(mk('Izin mengubah file: AKTIF', async () => {
      try {
        const r = await fetch('/api/automations/update', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ id: t.id, allow_mutations: false }) });
        const j = await r.json().catch(() => ({}));
        if (!r.ok) return toast(j.error || 'Gagal mengubah izin tugas');
        await renderAutomationsPage();
      } catch (_) { toast('Server tidak terjangkau'); }
    }));
  } else {
    acts.appendChild(mk('Izin mengubah file: NONAKTIF', async () => {
      if (!confirm('Izinkan tugas ini mengubah file dan menjalankan perintah saat berjalan otomatis?')) return;
      try {
        const r = await fetch('/api/automations/update', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ id: t.id, allow_mutations: true }) });
        const j = await r.json().catch(() => ({}));
        if (!r.ok) return toast(j.error || 'Gagal mengubah izin tugas');
        await renderAutomationsPage();
      } catch (_) { toast('Server tidak terjangkau'); }
    }));
  }
  acts.appendChild(mk(t.enabled ? 'Jeda' : 'Lanjutkan', async () => {
    try {
      const r = await fetch('/api/automations/update', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ id: t.id, enabled: !t.enabled }) });
      const j = await r.json().catch(() => ({}));
      if (!r.ok) return toast(j.error || 'Gagal memperbarui tugas');
      await renderAutomationsPage();
    } catch (_) { toast('Server tidak terjangkau'); }
  }));
  acts.appendChild(mk('Hapus', async () => {
    if (!confirm('Hapus tugas otomatis "' + t.name + '"?')) return;
    try {
      const r = await fetch('/api/automations/delete', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ id: t.id }) });
      const j = await r.json().catch(() => ({}));
      if (!r.ok) return toast(j.error || 'Gagal menghapus tugas');
      await renderAutomationsPage();
    } catch (_) { toast('Server tidak terjangkau'); }
  }));
  return row;
}

if ($('#moreBrowse')) $('#moreBrowse').onclick = () => { els.morePop.classList.add('hidden'); openPage('plugins'); window.open('https://github.com/cfrouter/cfcode/blob/main/docs/plugins.md', '_blank', 'noopener'); };
if ($('#moreCreate')) $('#moreCreate').onclick = async () => { els.morePop.classList.add('hidden'); await createPluginScaffold(); openPage('plugins'); };

/* ---------- boot ---------- */
// Token/nonce sudah ditukar jadi cookie HttpOnly oleh server saat halaman
// dimuat; hapus keduanya dari address bar/history supaya tidak bocor.
if (/[?&](t|n)=/.test(location.search)) {
  try { history.replaceState({}, '', location.pathname + location.hash); } catch (_) {}
}
autoGrow();
loadConfig();
state.busyPoll = setInterval(() => { if (!state.current) loadConfig().catch(() => {}); }, 2500);
renderDock();
showEmpty(true);
loadBackends();
loadPlugins();
loadSessions();
if ('serviceWorker' in navigator) navigator.serviceWorker.register('/sw.js').catch(() => {});


/* ---------- Connectors (Telegram / Discord / MCP) ---------- */
async function loadConnectors() {
  try {
    const r = await fetch('/api/connectors');
    if (!r.ok) throw new Error('HTTP ' + r.status);
    state.connectors = await r.json();
  } catch (_) {
    state.connectors = null;
  }
}

function cnEl(tag, cls, text) {
  const d = document.createElement(tag);
  if (cls) d.className = cls;
  if (text !== undefined) d.textContent = text;
  return d;
}

function cnInput(type, value, placeholder) {
  const i = document.createElement('input');
  i.type = type;
  i.className = 'cn-input';
  i.value = value || '';
  if (placeholder) i.placeholder = placeholder;
  i.autocomplete = 'off';
  return i;
}

function cnField(labelText, input, hint) {
  const w = cnEl('div', 'cn-field');
  const l = cnEl('label', 'muted small', labelText);
  if (!input.id) input.id = 'cnField-' + labelText.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '');
  l.htmlFor = input.id;
  w.append(l, input);
  if (hint) w.append(cnEl('small', 'cn-hint', hint));
  return w;
}

function renderConnectorsPage() {
  els.pageTitle.textContent = 'Connectors';
  els.pageSub.textContent = 'Telegram bot, Discord bot, dan server MCP';
  els.pageActions.innerHTML = '';
  const refresh = document.createElement('button');
  refresh.className = 'btn ghost sm';
  refresh.textContent = 'Muat ulang';
  refresh.onclick = () => renderConnectorsPage();
  els.pageActions.appendChild(refresh);
  els.pageBody.innerHTML = '';
  els.pageBody.appendChild(cnEl('div', 'page-empty', 'Memuat…'));
  loadConnectors().then(() => {
    if (state.page !== 'connectors') return;
    const c = state.connectors;
    state.connectorServers = c && c.mcp && Array.isArray(c.mcp.servers)
      ? c.mcp.servers.map((s) => ({ name: s.name || '', command: s.command || '', args: (s.args || []).join(' '), enabled: s.enabled !== false }))
      : [];
    paintConnectorsPage();
  });
}

function paintConnectorsPage() {
  if (state.page !== 'connectors') return;
  const c = state.connectors;
  els.pageBody.innerHTML = '';
  if (!c) {
    els.pageBody.appendChild(cnEl('div', 'page-empty', 'Gagal memuat connectors'));
    return;
  }

  // ---- Telegram ----
  const tg = cnEl('div', 'cn-section');
  const tgHead = cnEl('div', 'cn-head');
  tgHead.append(cnEl('b', '', 'Telegram bot'));
  tgHead.append(cnEl('span', 'cn-status', c.running && c.running.telegram ? 'berjalan' : 'nonaktif'));
  tg.append(tgHead);
  const tgEn = document.createElement('input');
  tgEn.type = 'checkbox'; tgEn.id = 'cnTgEnabled'; tgEn.checked = !!c.telegram.enabled;
  const tgEnWrap = cnEl('label', 'cn-check');
  tgEnWrap.append(tgEn, cnEl('span', '', 'Aktifkan Telegram bot'));
  tg.append(tgEnWrap);
  const tgTok = cnInput('password', '', c.telegram.has_token ? 'tersimpan (' + c.telegram.token_masked + ') — kosongkan untuk mempertahankan' : '123456:ABC-DEF…');
  tgTok.id = 'cnTgToken';
  tg.append(cnField('Bot token (BotFather)', tgTok, c.telegram.has_token ? 'Isi hanya jika ingin mengganti token; kosong = token lama dipakai.' : 'Belum ada token tersimpan.'));
  const tgAllow = cnInput('text', c.telegram.allow_chat_ids, 'contoh: 123456789,987654321');
  tgAllow.id = 'cnTgAllow';
  tg.append(cnField('Chat ID yang diizinkan (pisahkan koma)', tgAllow, 'Wajib diisi — bot menolak semua chat lain. Kirim pesan ke bot tanpa allowlist untuk melihat Chat ID Anda.'));
  if ((c.telegram.pending_chat_ids || []).length) {
    const pend = cnEl('div', 'cn-hint', 'Chat ID terdeteksi — klik untuk menambahkan: ');
    (c.telegram.pending_chat_ids || []).forEach((id) => {
      const b = document.createElement('button');
      b.className = 'btn ghost sm';
      b.textContent = id;
      b.onclick = () => {
        const inp = $('#cnTgAllow');
        const cur = inp.value.split(',').map((x) => x.trim()).filter(Boolean);
        if (!cur.includes(id)) cur.push(id);
        inp.value = cur.join(',');
        toast('Chat ID ' + id + ' ditambahkan — klik Simpan connectors');
      };
      pend.appendChild(b);
    });
    tg.append(pend);
  }
  els.pageBody.appendChild(tg);

  // ---- Discord ----
  const dc = cnEl('div', 'cn-section');
  const dcHead = cnEl('div', 'cn-head');
  dcHead.append(cnEl('b', '', 'Discord bot'));
  dcHead.append(cnEl('span', 'cn-status', c.running && c.running.discord ? 'berjalan' : 'nonaktif'));
  dc.append(dcHead);
  const dcEn = document.createElement('input');
  dcEn.type = 'checkbox'; dcEn.id = 'cnDcEnabled'; dcEn.checked = !!c.discord.enabled;
  const dcEnWrap = cnEl('label', 'cn-check');
  dcEnWrap.append(dcEn, cnEl('span', '', 'Aktifkan Discord bot'));
  dc.append(dcEnWrap);
  const dcTok = cnInput('password', '', c.discord.has_token ? 'tersimpan (' + c.discord.token_masked + ') — kosongkan untuk mempertahankan' : 'Token bot Discord');
  dcTok.id = 'cnDcToken';
  dc.append(cnField('Bot token', dcTok, c.discord.has_token ? 'Kosong = token lama dipakai.' : 'Belum ada token tersimpan.'));
  const dcChan = cnInput('text', c.discord.channel_id, 'contoh: 123456789012345678');
  dcChan.id = 'cnDcChannel';
  dc.append(cnField('Channel ID (pisahkan koma)', dcChan, 'Minimal isi Channel ID atau User ID — pesan lain diabaikan.'));
  const dcUsers = cnInput('text', c.discord.allow_user_ids, 'contoh: 234567890123456789');
  dcUsers.id = 'cnDcAllow';
  dc.append(cnField('User ID yang diizinkan (pisahkan koma)', dcUsers, 'Opsional; jika diisi, hanya user tersebut yang dilayani.'));
  els.pageBody.appendChild(dc);

  // ---- MCP ----
  const mcpSec = cnEl('div', 'cn-section');
  const mcpHead = cnEl('div', 'cn-head');
  mcpHead.append(cnEl('b', '', 'MCP servers'));
  mcpHead.append(cnEl('span', 'cn-status', (c.mcp_tools || []).length + ' tool'));
  mcpSec.append(mcpHead);
  const list = cnEl('div', 'cn-mcp-list');
  list.id = 'cnMcpList';
  if (!state.connectorServers.length) {
    list.append(cnEl('div', 'cn-hint', 'Belum ada server MCP.'));
  }
  state.connectorServers.forEach((srv, idx) => {
    const row = cnEl('div', 'cn-row');
    const name = cnInput('text', srv.name, 'nama');
    name.oninput = () => { state.connectorServers[idx].name = name.value; };
    const cmd = cnInput('text', srv.command, 'command (mis. npx)');
    cmd.oninput = () => { state.connectorServers[idx].command = cmd.value; };
    const args = cnInput('text', srv.args, 'args (pisah spasi)');
    args.oninput = () => { state.connectorServers[idx].args = args.value; };
    const en = document.createElement('input');
    en.type = 'checkbox'; en.checked = !!srv.enabled; en.title = 'enabled';
    en.onchange = () => { state.connectorServers[idx].enabled = en.checked; };
    const rm = document.createElement('button');
    rm.className = 'btn ghost sm'; rm.textContent = 'Hapus';
    rm.onclick = () => { state.connectorServers.splice(idx, 1); paintConnectorsPage(); };
    row.append(name, cmd, args, en, rm);
    list.appendChild(row);
  });
  mcpSec.appendChild(list);
  const addBtn = document.createElement('button');
  addBtn.className = 'btn ghost sm'; addBtn.textContent = 'Tambah server MCP';
  addBtn.onclick = () => { state.connectorServers.push({ name: '', command: '', args: '', enabled: true }); paintConnectorsPage(); };
  mcpSec.appendChild(addBtn);
  if ((c.mcp_tools || []).length) {
    mcpSec.appendChild(cnEl('div', 'cn-hint', 'Tool terdeteksi: ' + c.mcp_tools.join(', ') + ' — dipanggil model sebagai tool (butuh persetujuan).'));
  } else {
    mcpSec.appendChild(cnEl('div', 'cn-hint', 'Simpan lalu tunggu ±5 detik; tool MCP muncul otomatis dan dipanggil model sebagai mcp_<server>_<tool> (butuh persetujuan).'));
  }
  const mcpErrs = c.mcp_errors || {};
  for (const [srvName, errText] of Object.entries(mcpErrs)) {
    mcpSec.appendChild(cnEl('div', 'cn-hint', 'Gagal memuat MCP ' + srvName + ': ' + errText));
  }
  els.pageBody.appendChild(mcpSec);

  const save = document.createElement('button');
  save.className = 'btn primary'; save.id = 'cnSave'; save.textContent = 'Simpan connectors';
  save.onclick = saveConnectorsPage;
  els.pageBody.appendChild(save);
}

async function saveConnectorsPage() {
  const tg = { enabled: $('#cnTgEnabled').checked, allow_chat_ids: $('#cnTgAllow').value };
  const tgTok = $('#cnTgToken').value.trim();
  if (tgTok) tg.token = tgTok;
  const dc = {
    enabled: $('#cnDcEnabled').checked,
    channel_id: $('#cnDcChannel').value,
    allow_user_ids: $('#cnDcAllow').value,
  };
  const dcTok = $('#cnDcToken').value.trim();
  if (dcTok) dc.token = dcTok;
  const servers = state.connectorServers.map((s) => ({
    name: (s.name || '').trim(),
    command: (s.command || '').trim(),
    args: String(s.args || '').split(/\s+/).filter(Boolean),
    enabled: !!s.enabled,
  }));
  try {
    const r = await fetch('/api/connectors', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ telegram: tg, discord: dc, mcp: { servers } }),
    });
    const j = await r.json().catch(() => ({}));
    if (!r.ok) return toast(j.error || 'Gagal menyimpan connectors');
    toast('Connectors tersimpan');
    await loadConnectors();
    paintConnectorsPage();
  } catch (_) { toast('Server tidak terjangkau'); }
}


/* ---------- in-app update banner (desktop) ---------- */
const desktopUpdates = window.cfcodeDesktop && window.cfcodeDesktop.updates;
let updateDismissed = '';
let updateBannerVid = '';
let updateBannerClick = null;

function renderUpdateBanner(st) {
  const box = $('#updateBanner');
  if (!box) return;
  if (!desktopUpdates || !st) { box.classList.add('hidden'); return; }
  const status = st.status || 'idle';
  const vid = status + ':' + (st.version || '');
  if (status === 'idle' || status === 'up-to-date') { box.classList.add('hidden'); return; }
  if (updateDismissed === vid) { box.classList.add('hidden'); return; }
  updateBannerVid = vid;
  const text = $('#ubText');
  const primary = $('#ubPrimary');
  const secondary = $('#ubSecondary');
  const bar = $('#ubBar');
  const fill = $('#ubBarFill');
  const v = st.version ? 'v' + st.version : '';
  let label = '';
  let primaryLabel = 'Unduh';
  let showPrimary = true;
  let primaryDisabled = false;
  let barVisible = false;
  if (status === 'checking') {
    label = 'Memeriksa pembaruan…';
    showPrimary = false;
  } else if (status === 'available' || status === 'manual-available') {
    label = 'Pembaruan ' + v + ' tersedia';
    primaryLabel = 'Unduh';
  } else if (status === 'downloading') {
    label = 'Mengunduh pembaruan ' + v + (st.percent ? ' — ' + st.percent + '%' : '…');
    showPrimary = false;
    barVisible = true;
  } else if (status === 'downloaded' || status === 'manual-downloaded') {
    label = 'Pembaruan ' + v + ' siap dipasang';
    primaryLabel = status === 'downloaded' ? 'Restart & pasang' : 'Buka installer';
    barVisible = true;
  } else if (status === 'error') {
    label = 'Pembaruan gagal: ' + (st.message || 'kesalahan');
    primaryLabel = 'Coba lagi';
  }
  box.classList.remove('hidden');
  text.textContent = label;
  primary.classList.toggle('hidden', !showPrimary);
  primary.disabled = primaryDisabled;
  primary.textContent = primaryLabel;
  bar.classList.toggle('hidden', !barVisible);
  if (fill) fill.style.width = Math.max(0, Math.min(100, st.percent || 0)) + '%';
  secondary.textContent = 'Tutup';
  updateBannerClick = async () => {
    try {
      if (status === 'available' || status === 'manual-available') {
        primary.disabled = true;
        await desktopUpdates.download();
      } else if (status === 'downloaded' || status === 'manual-downloaded') {
        await desktopUpdates.install();
      } else if (status === 'error') {
        const st2 = await desktopUpdates.check();
        if (st2 && (st2.status === 'available' || st2.status === 'manual-available')) {
          await desktopUpdates.download();
        }
      }
    } catch (_) {
      toast('Gagal memproses pembaruan');
      primary.disabled = false;
    }
  };
}

if (desktopUpdates) {
  if ($('#ubPrimary')) $('#ubPrimary').onclick = () => { if (updateBannerClick) updateBannerClick(); };
  if ($('#ubSecondary')) $('#ubSecondary').onclick = () => {
    const box = $('#updateBanner');
    if (box) {
      updateDismissed = updateBannerVid; // disembunyikan sampai status berubah
      box.classList.add('hidden');
    }
  };
  try { desktopUpdates.onStatus((st) => { renderUpdateBanner(st); }); } catch (_) {}
  desktopUpdates.status().then((st) => renderUpdateBanner(st)).catch(() => {});
  // Saat manual check dari modal Profil, reset dismiss agar banner muncul lagi.
  if ($('#pfUpdate')) {
    const orig = $('#pfUpdate').onclick;
    $('#pfUpdate').onclick = async (e) => { updateDismissed = ''; if (orig) await orig(e); };
  }
}
