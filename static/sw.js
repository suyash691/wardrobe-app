// Offline strategy:
//  - static assets: cache first;
//  - photos: cache first (immutable per id);
//  - pages: network first, fall back to the last copy, then /offline;
//  - POSTs to .../wear while offline are queued in IndexedDB and replayed
//    when connectivity returns (Background Sync where available, else on
//    the next page load).
const VERSION = 'v1';
const STATIC = 'static-' + VERSION;
const PAGES = 'pages-' + VERSION;
const PHOTOS = 'photos-' + VERSION;
const OFFLINE_URL = '/offline';

self.addEventListener('install', (e) => {
  e.waitUntil(caches.open(STATIC).then((c) => c.addAll(['/static/app.css', '/static/app.js', '/static/icon.svg', OFFLINE_URL])).then(() => self.skipWaiting()));
});

self.addEventListener('activate', (e) => {
  e.waitUntil(caches.keys().then((keys) => Promise.all(keys.filter((k) => !k.endsWith(VERSION)).map((k) => caches.delete(k)))).then(() => self.clients.claim()));
});

self.addEventListener('fetch', (e) => {
  const req = e.request;
  const url = new URL(req.url);
  if (url.origin !== self.location.origin) return;
  if (req.method === 'POST' && /\/items\/\d+\/wear$/.test(url.pathname)) {
    e.respondWith(fetch(req.clone()).catch(() => queueWear(req)));
    return;
  }
  if (req.method !== 'GET') return;
  if (url.pathname.startsWith('/static/')) {
    e.respondWith(cacheFirst(STATIC, req));
  } else if (url.pathname.startsWith('/photos/') || /\/(receipt|photo)$/.test(url.pathname)) {
    e.respondWith(cacheFirst(PHOTOS, req));
  } else if (req.headers.get('accept') && req.headers.get('accept').includes('text/html')) {
    e.respondWith(networkFirst(req));
  }
});

async function cacheFirst(name, req) {
  const cache = await caches.open(name);
  const hit = await cache.match(req);
  if (hit) return hit;
  const res = await fetch(req);
  if (res.ok) cache.put(req, res.clone());
  return res;
}

async function networkFirst(req) {
  const cache = await caches.open(PAGES);
  try {
    const res = await fetch(req);
    if (res.ok && !res.redirected) cache.put(req, res.clone());
    return res;
  } catch (err) {
    const hit = await cache.match(req);
    if (hit) return hit;
    return caches.match(OFFLINE_URL);
  }
}

// ---- offline wear queue -------------------------------------------------
function db() {
  return new Promise((resolve, reject) => {
    const open = indexedDB.open('wardrobe', 1);
    open.onupgradeneeded = () => open.result.createObjectStore('queue', { autoIncrement: true });
    open.onsuccess = () => resolve(open.result);
    open.onerror = () => reject(open.error);
  });
}

async function queueWear(req) {
  const body = await req.text();
  const d = await db();
  await new Promise((resolve, reject) => {
    const tx = d.transaction('queue', 'readwrite');
    tx.objectStore('queue').add({ url: req.url, body, headers: [...req.headers], at: Date.now() });
    tx.oncomplete = resolve;
    tx.onerror = () => reject(tx.error);
  });
  if (self.registration.sync) {
    try { await self.registration.sync.register('wear-queue'); } catch (e) { /* no background sync */ }
  }
  return new Response(null, { status: 303, headers: { Location: new URL(req.url).pathname.replace(/\/wear$/, '') + '?queued=1' } });
}

async function replayQueue() {
  const d = await db();
  const entries = await new Promise((resolve, reject) => {
    const tx = d.transaction('queue', 'readonly');
    const req = tx.objectStore('queue').getAll();
    const keys = tx.objectStore('queue').getAllKeys();
    tx.oncomplete = () => resolve(req.result.map((v, i) => ({ key: keys.result[i], v })));
    tx.onerror = () => reject(tx.error);
  });
  for (const { key, v } of entries) {
    try {
      const res = await fetch(v.url, { method: 'POST', body: v.body, headers: v.headers, redirect: 'manual' });
      if (res.status >= 500) throw new Error('server');
      await new Promise((resolve) => { const tx = d.transaction('queue', 'readwrite'); tx.objectStore('queue').delete(key); tx.oncomplete = resolve; });
    } catch (e) {
      return; // still offline; try again later
    }
  }
}

self.addEventListener('sync', (e) => { if (e.tag === 'wear-queue') e.waitUntil(replayQueue()); });
self.addEventListener('message', (e) => { if (e.data === 'replay') e.waitUntil(replayQueue()); });
