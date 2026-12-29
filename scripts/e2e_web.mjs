// E2E smoke test Web UI cfcode: fake upstream SSE + Playwright Chromium.
// Menguji: chat teks, modal profil (mock /api/usage), tool call + approval,
// dan folder workspace. Jalankan dari direktori yang punya node_modules/playwright.
import http from 'node:http';
import { spawn } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { chromium } from 'playwright';

const BIN = path.resolve(process.env.CFCODE_BIN || './dist/cfcode-linux-amd64');
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

function fail(msg) {
  console.error('E2E GAGAL:', msg);
  process.exit(1);
}

// 1. Fake upstream OpenAI-compatible (SSE).
const upstream = http.createServer((req, res) => {
  if (req.url.endsWith('/models')) {
    res.writeHead(200, { 'content-type': 'application/json' });
    res.end(JSON.stringify({ data: [{ id: 'm-test' }] }));
    return;
  }
  let raw = '';
  req.on('data', (c) => (raw += c));
  req.on('end', () => {
    let msgs = [];
    try { msgs = JSON.parse(raw).messages || []; } catch (_) {}
    const last = msgs[msgs.length - 1] || {};
    const userText = [...msgs].reverse().find((m) => m.role === 'user')?.content || '';
    res.writeHead(200, { 'content-type': 'text/event-stream', 'cache-control': 'no-cache' });
    const send = (o) => res.write('data: ' + JSON.stringify(o) + '\n\n');
    const done = (reason) => {
      send({ choices: [{ delta: {}, finish_reason: reason }] });
      send({ usage: { prompt_tokens: 1, completion_tokens: 1, total_tokens: 2 } });
      res.write('data: [DONE]\n\n');
      res.end();
    };

    if (last.role === 'user' && userText.includes('tulis file')) {
      send({ choices: [{ delta: { tool_calls: [{ index: 0, id: 'call_e2e', type: 'function', function: { name: 'write_file', arguments: '' } }] } }] });
      send({ choices: [{ delta: { tool_calls: [{ index: 0, function: { arguments: JSON.stringify({ path: 'e2e.txt', content: 'dari e2e' }) } }] } }] });
      done('tool_calls');
      return;
    }
    if (last.role === 'tool') {
      send({ choices: [{ delta: { content: 'SELESAI E2E' }, finish_reason: null }] });
      done('stop');
      return;
    }
    send({ choices: [{ delta: { content: 'Halo dari E2E' }, finish_reason: null }] });
    done('stop');
  });
});
await new Promise((r) => upstream.listen(0, '127.0.0.1', r));
const upPort = upstream.address().port;

// 2. HOME & workspace terisolasi.
const home = fs.mkdtempSync(path.join(os.tmpdir(), 'cfcode-e2e-home-'));
const ws = fs.mkdtempSync(path.join(os.tmpdir(), 'cfcode-e2e-ws-'));
fs.mkdirSync(path.join(home, '.cfcode'), { recursive: true });
fs.writeFileSync(
  path.join(home, '.cfcode', 'config.json'),
  JSON.stringify({
    base_url: `http://127.0.0.1:${upPort}/v1`,
    api_key: 'sk-e2e-1234567890abcdef',
    model: 'm-test',
    auto_approve: false,
    max_turns: 10,
    context_limit: 100000,
  }),
  { mode: 0o600 }
);
fs.writeFileSync(path.join(ws, 'hello.txt'), 'isi workspace');

// 3. Jalankan server web cfcode.
const token = 'e2etoken1234567890abcdef';
const port = 8800 + Math.floor(Math.random() * 400);
const child = spawn(BIN, ['web', '--port', `127.0.0.1:${port}`], {
  cwd: ws,
  env: { ...process.env, HOME: home, CFCODE_WEB_TOKEN: token },
  stdio: ['ignore', 'pipe', 'pipe'],
});
child.stderr.on('data', (d) => process.stderr.write('[cfcode] ' + d));
let childExited = false;
child.on('exit', () => (childExited = true));

async function cleanup() {
  try { child.kill(); } catch {}
  try { upstream.close(); } catch {}
}
process.on('exit', () => { try { child.kill(); } catch {} });

// 4. Tunggu siap.
let ready = false;
for (let i = 0; i < 100; i++) {
  if (childExited) fail('server cfcode keluar sebelum siap');
  try {
    const r = await fetch(`http://127.0.0.1:${port}/api/config`, { headers: { 'X-Cfcode-Token': token } });
    if (r.ok) { ready = true; break; }
  } catch {}
  await sleep(200);
}
if (!ready) fail('server cfcode tidak siap dalam 20 detik');

// 5. Playwright.
const browser = await chromium.launch();
const page = await browser.newPage();
const errors = [];
page.on('pageerror', (e) => errors.push('pageerror: ' + e));
page.on('console', (m) => { if (m.type() === 'error') errors.push('console: ' + m.text()); });

const mockUsage = {
  available: true, key_masked: 'sk-e2e…cdef', key_name: 'E2E',
  requests: 12, ok: 11, errors: 1,
  today: { requests: 3, tokens: 1200, cost: 0.5 },
  last_7d: { requests: 12, tokens: 9000, cost: 2.25 },
  tokens_in: 5000, tokens_out: 3000, tokens_cached: 1000, tokens_total: 9000,
  quota: { unlimited: false, used: 4000, quota: 10000, remaining: 6000, pct: 40, window: true, window_hours: 5, reset_at: '2026-12-27T00:00:00Z' },
  models: [{ model: 'gpt-6-sol', requests: 4, tokens_total: 4000, cost: 1.5 }],
  fetched_at: '2026-12-26T02:00:00Z',
};
await page.route('**/api/usage*', (route) => route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(mockUsage) }));

try {
  await page.goto(`http://127.0.0.1:${port}/?t=${token}`, { waitUntil: 'domcontentloaded' });
  await page.waitForSelector('#input', { timeout: 15000 });
  const headline = (await page.textContent('.headline-title')) || '';
  if (!headline.includes('Apa yang ingin Anda kerjakan?')) fail('headline salah: ' + headline);

  // Model picker: daftar model dari /api/models (m-test dari fake upstream).
  await page.click('#modelBtn');
  let modelsShown = false;
  for (let i = 0; i < 40; i++) {
    const items = await page.locator('.model-item').allInnerTexts();
    if (items.includes('m-test')) { modelsShown = true; break; }
    await sleep(250);
  }
  if (!modelsShown) fail('daftar model tidak muncul di picker');
  await page.click('#modelBtn'); // tutup popover

  // Chat teks biasa.
  await page.fill('#input', 'halo e2e');
  await page.click('#send');
  let got = false;
  for (let i = 0; i < 60; i++) {
    const txt = await page.locator('#thread').innerText();
    if (txt.includes('Halo dari E2E')) { got = true; break; }
    await sleep(500);
  }
  if (!got) fail('balasan upstream tidak muncul di thread');

  // Profil & pemakaian (mock /api/usage).
  await page.click('#profileBtn');
  let prof = '';
  for (let i = 0; i < 40; i++) {
    prof = await page.locator('#profileModal').innerText();
    if (prof.includes('10,000')) break;
    await sleep(250);
  }
  if (!prof.includes('4,000 / 10,000') || !prof.includes('40.0%') || !prof.includes('gpt-6-sol')) {
    fail('modal profil tidak menampilkan kuota/pemakaian: ' + prof.slice(0, 300));
  }
  await page.click('#profileClose2');
  const hiddenProf = await page.locator('#profileModal').evaluate((el) => el.classList.contains('hidden'));
  if (!hiddenProf) fail('modal profil tidak tertutup');

  // Tool call + approval.
  await page.fill('#input', 'tolong tulis file');
  await page.click('#send');
  await page.waitForSelector('.approval button[data-a="allow"]', { timeout: 20000 });
  await page.click('.approval button[data-a="allow"]');
  let done = false;
  for (let i = 0; i < 60; i++) {
    const txt = await page.locator('#thread').innerText();
    if (txt.includes('SELESAI E2E')) { done = true; break; }
    await sleep(500);
  }
  if (!done) fail('turn setelah approval tidak selesai');
  if (!fs.existsSync(path.join(ws, 'e2e.txt'))) fail('write_file tidak membuat e2e.txt');

  // Halaman Settings (sejak v0.2.3 berupa halaman penuh; modal lama lewat "Pengaturan cepat").
  await page.click('#openSettings');
  await page.waitForSelector('#gsKey', { timeout: 10000 });
  const settingsTitle = await page.textContent('#pageTitle');
  if (settingsTitle !== 'Settings') fail('judul halaman Settings salah: ' + settingsTitle);
  await page.click('#pageBack');
  await page.waitForSelector('#input', { timeout: 10000 });

  // Connectors page (Telegram/Discord/MCP).
  await page.click('#connectorBtn');
  await page.waitForSelector('#cnTgEnabled', { timeout: 10000 });
  const title = await page.textContent('#pageTitle');
  if (title !== 'Connectors') fail('judul halaman Connectors salah: ' + title);
  for (const sel of ['#cnTgEnabled', '#cnDcEnabled', '#cnMcpList', '#cnSave']) {
    if ((await page.locator(sel).count()) === 0) fail('elemen connectors hilang: ' + sel);
  }
  await page.click('#pageBack');

  if (errors.length) fail('console/page error: ' + errors.join(' | '));
  console.log('E2E OK: headline, chat SSE, profil+kuota, approval tool, settings, 0 console error');
} catch (e) {
  fail(e && e.message ? e.message : String(e));
} finally {
  await browser.close().catch(() => {});
  await cleanup();
}
process.exit(0);
