const assert = require('node:assert/strict');
const fs = require('node:fs');
const http = require('node:http');
const path = require('node:path');
const test = require('node:test');
const { chromium } = require('playwright');

const webRoot = process.env.CFCODE_WEBUI_DIR || path.resolve(__dirname, '../webui');
let server;
let browser;
let baseUrl;
let configContext = { tokens: 1234, limit: 10000, messages: 8, system: 111, tools: 222, chat: 901 };

function serveStatic(req, res) {
  const requestPath = new URL(req.url, 'http://localhost').pathname;
  const filePath = path.resolve(webRoot, '.' + (requestPath === '/' ? '/index.html' : requestPath));
  if (!filePath.startsWith(webRoot + path.sep)) {
    res.writeHead(403).end();
    return;
  }
  fs.readFile(filePath, (error, contents) => {
    if (error) { res.writeHead(404).end(); return; }
    const type = filePath.endsWith('.html') ? 'text/html' : filePath.endsWith('.css') ? 'text/css' : 'text/javascript';
    res.writeHead(200, { 'Content-Type': type + '; charset=utf-8' }).end(contents);
  });
}

async function openApp() {
  const page = await browser.newPage();
  page.on('pageerror', (error) => { throw error; });
  await page.route('**/api/**', async (route) => {
    const pathname = new URL(route.request().url()).pathname;
    let status = 200;
    let payload = {};
    switch (pathname) {
      case '/api/config':
        payload = { model: 'test-model', workspace: '/tmp/workspace', has_key: true, context: configContext };
        break;
      case '/api/sessions':
        payload = { sessions: [{ name: 'loaded.json', title: 'Loaded session', turns: 1 }] };
        break;
      case '/api/sessions/load':
        payload = { name: 'loaded.json', messages: [{ role: 'user', text: 'Loaded conversation' }] };
        break;
      case '/api/reset':
        configContext = { tokens: 0, limit: 0, messages: 0 };
        payload = {};
        break;
      case '/api/backends':
        payload = { backends: [] };
        break;
      case '/api/plugins':
        payload = { plugins: [], commands: [] };
        break;
      case '/api/automations':
        status = 503;
        payload = { error: 'fixture unavailable' };
        break;
      case '/api/connectors':
        payload = {
          telegram: { enabled: false, has_token: false, token_masked: '', allow_chat_ids: '', pending_chat_ids: [] },
          discord: { enabled: false, has_token: false, token_masked: '', channel_id: '', allow_user_ids: '' },
          mcp: { servers: [], tools: [] }, mcp_tools: [], mcp_errors: {}, running: {},
        };
        break;
      case '/api/usage':
        payload = { available: true, quota: { used: 0, quota: 100 }, today: {}, last_7d: {}, models: [] };
        break;
      case '/api/file/undo':
        payload = { ok: true, path: '/tmp/workspace/demo.txt' };
        break;
      case '/api/desktop/diagnostics':
        payload = { app_version: '0.2.2', server_version: '0.2.2', workspace: '/tmp/workspace', server_status: 'berjalan', log_path: '/tmp/cfcode.log' };
        break;
      default:
        payload = {};
    }
    await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(payload) });
  });
  await page.goto(baseUrl);
  await page.waitForSelector('#sessions .session');
  return page;
}

test.before(async () => {
  server = http.createServer(serveStatic);
  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
  baseUrl = `http://127.0.0.1:${server.address().port}/`;
  browser = await chromium.launch({ headless: true, args: ['--no-sandbox'] });
});

test.after(async () => {
  if (browser) await browser.close();
  if (server) await new Promise((resolve) => server.close(resolve));
});

test('desktop diagnostics and update handlers are visible without Web API', async () => {
  const page = await openApp();
  let diagnosticsCalled = false;
  await page.exposeFunction('__cfDiagnostics', () => { diagnosticsCalled = true; return { app_version: '0.2.1', server_version: '0.2.1', workspace: '/tmp/workspace', server_status: 'berjalan', log_path: '/tmp/cfcode.log' }; });
  await page.evaluate(() => { window.cfcodeDesktop = { diagnostics: () => window.__cfDiagnostics(), restartServer: async () => ({ ok: true }) }; });
  try {
    await page.locator('#profileBtn').click();
    await page.waitForFunction(() => !document.querySelector('#profileModal').classList.contains('hidden'));
    assert.match(await page.locator('#pfDiag').innerText(), /Server lokal[\s\S]*0\.2\.1/);
    assert.match(await page.locator('#pfDiag').innerText(), /Restart server lokal/);
    assert.equal(diagnosticsCalled, true);
  } finally { await page.close(); }
});


test('profile focus, connector labels, session context reset, and automation error state', async () => {
  const page = await openApp();
  try {
    await page.locator('#profileBtn').click();
    await page.waitForFunction(() => !document.querySelector('#profileModal').classList.contains('hidden'));
    assert.equal(await page.evaluate(() => document.activeElement.id), 'profileClose', 'opening profile should move focus inside');
    await page.locator('#profileClose2').focus();
    await page.keyboard.press('Tab');
    assert.equal(await page.evaluate(() => document.activeElement.id), 'profileClose', 'Tab should wrap at the end');
    await page.keyboard.press('Shift+Tab');
    assert.equal(await page.evaluate(() => document.activeElement.id), 'profileClose2', 'Shift+Tab should wrap at the start');
    await page.locator('#profileBtn').evaluate((el) => el.focus());
    assert.equal(await page.evaluate(() => document.activeElement.id), 'profileClose', 'focus should remain inside the modal');
    await page.locator('#profileClose').click();
    assert.equal(await page.evaluate(() => document.activeElement.id), 'profileBtn', 'closing profile should restore focus to its trigger');

    await page.locator('#connectorBtn').click();
    await page.waitForSelector('#cnSave');
    const labels = await page.locator('.cn-field label').evaluateAll((items) => items.map((label) => ({
      text: label.textContent,
      for: label.htmlFor,
      controlId: label.control?.id || '',
    })));
    assert.equal(labels.length, 5);
    for (const label of labels) {
      assert.ok(label.for, `label should have a stable for id: ${label.text}`);
      assert.equal(label.controlId, label.for, `label should reference its input: ${label.text}`);
    }
    assert.deepEqual(labels.map((label) => label.for), ['cnTgToken', 'cnTgAllow', 'cnDcToken', 'cnDcChannel', 'cnDcAllow']);

    await page.locator('#autoBtn').click();
    const automationError = page.locator('#pageBody [role="alert"]');
    await automationError.waitFor();
    assert.match(await automationError.innerText(), /gagal memuat.*tugas otomatis/i);
    assert.doesNotMatch(await page.locator('#pageBody').innerText(), /belum ada tugas otomatis/i);
    assert.equal(await automationError.locator('button').innerText(), 'Coba lagi');

    await page.locator('#ctxMeter').evaluate((el) => el.click());
    assert.match(await page.locator('#dockDialog').innerText(), /Prompt sistem/);
    await page.locator('#sessions .session').click();
    await page.waitForFunction(() => document.querySelector('#thread').textContent.includes('Loaded conversation'));
    await page.locator('#ctxMeter').evaluate((el) => el.click());
    const loadedContext = await page.locator('#dockDialog').innerText();
    assert.doesNotMatch(loadedContext, /Prompt sistem|Skema tool|Percakapan/);
    assert.match(loadedContext, /Terpakai\s+~0 tok/);

    await page.locator('#newChat').click();
    await page.waitForFunction(() => document.querySelector('#thread').children.length === 0);
    await page.locator('#ctxMeter').evaluate((el) => el.click());
    const resetContext = await page.locator('#dockDialog').innerText();
    assert.doesNotMatch(resetContext, /Prompt sistem|Skema tool|Percakapan/);
    assert.match(resetContext, /Terpakai\s+~0 tok/);
  } finally {
    await page.close();
  }
});
