const CACHE = 'cfcode-shell-v29';
const SHELL = ['/index.html', '/style.css', '/app.js', '/manifest.json', '/icon.svg', '/icon-192.png', '/icon-512.png', '/apple-touch-icon.png', '/fonts/instrument-serif.woff2'];

// Asset URL di index.html membawa ?v=<hash> (ditulis server). Ambil URL aset
// dari HTML supaya cache selalu berisi versi yang cocok dengan HTML tersebut
// (tidak ada pencampuran HTML baru + JS/CSS lama).
function assetUrlsFromHtml(html) {
  const out = [];
  const re = /(?:src|href)="(\/(?:app\.js|style\.css)(?:\?v=[0-9a-f]+)?)"/g;
  let m;
  while ((m = re.exec(html || ''))) out.push(m[1]);
  return out;
}

async function cacheVersionedAssets(cache, html) {
  const urls = assetUrlsFromHtml(html);
  await Promise.allSettled(urls.map((u) => cache.add(u)));
  return urls;
}

self.addEventListener('install', (e) => {
  e.waitUntil(
    caches.open(CACHE)
      .then(async (c) => {
        await Promise.allSettled(SHELL.map((u) => c.add(u)));
        // index.html memuat /app.js?v=<hash> & /style.css?v=<hash>: cache juga
        // URL berversi itu supaya boot offline memakai versi yang sama.
        try {
          const res = await fetch('/index.html');
          if (res && res.ok) {
            const html = await res.text();
            await c.put('/index.html', new Response(html, { headers: res.headers }));
            await cacheVersionedAssets(c, html);
          }
        } catch (_) {}
      })
      .then(() => self.skipWaiting())
  );
});

self.addEventListener('activate', (e) => {
  e.waitUntil(
    caches.keys()
      .then((keys) => Promise.all(keys.filter((k) => k !== CACHE).map((k) => caches.delete(k))))
      .then(() => self.clients.claim())
  );
});

self.addEventListener('fetch', (e) => {
  const req = e.request;
  if (req.method !== 'GET') return;
  const url = new URL(req.url);
  if (url.origin !== self.location.origin) return;
  if (url.pathname.startsWith('/api/')) return;

  // Navigasi (HTML): network-first supaya update terlihat; fallback cache.
  if (req.mode === 'navigate') {
    e.respondWith(
      fetch(req)
        .then((res) => {
          if (res && res.ok) {
            const copy = res.clone();
            copy.text().then((html) => {
              caches.open(CACHE).then((c) => {
                c.put('/index.html', new Response(html, { headers: { 'Content-Type': 'text/html; charset=utf-8' } })).catch(() => {});
                cacheVersionedAssets(c, html).catch(() => {});
              }).catch(() => {});
            }).catch(() => {});
          }
          return res;
        })
        .catch(() => caches.match('/index.html').then((r) => r || new Response('Offline', { status: 503, headers: { 'Content-Type': 'text/plain' } })))
    );
    return;
  }

  // Aset: cache-first per URL eksak (termasuk ?v=<hash>), tanpa fallback ke
  // path polos supaya JS/CSS versi lain tidak pernah tercampur dengan HTML.
  const isAppAsset = url.pathname === '/app.js' || url.pathname === '/style.css';
  e.respondWith(
    caches.match(req).then((hit) => {
      if (hit) return hit;
      if (isAppAsset && url.search === '') {
        // Precache SHELL (tanpa ?v=) untuk boot offline pertama.
        return caches.match(new Request(url.origin + url.pathname)).then((plain) => plain || fetchAndUpdate(req));
      }
      return fetchAndUpdate(req);
    })
  );
});

function fetchAndUpdate(req) {
  return fetch(req)
    .then((res) => {
      if (res && res.ok && res.type === 'basic') {
        const copy = res.clone();
        caches.open(CACHE).then((c) => c.put(req, copy)).catch(() => {});
      }
      return res;
    })
    .catch(() => new Response('Offline', { status: 503, headers: { 'Content-Type': 'text/plain' } }));
}
