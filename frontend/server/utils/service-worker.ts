// The service worker source served from /sw.js. It is rendered per build with
// the Nuxt build id so a new deploy always produces a new worker script, which
// is what makes the browser install the new version and clean old caches.
//
// Keep this file's template string free of backticks and ${} markers: the
// rendered worker uses plain ES2019 JavaScript that runs in every target browser.

const WORKER_SOURCE = String.raw`
const VERSION = __DR_VERSION__;
const SHELL_CACHE = 'downradar-shell-' + VERSION;
const PAGES_CACHE = 'downradar-pages-' + VERSION;
const CACHE_PREFIX = 'downradar-';
const MAX_PAGE_ENTRIES = 30;
const MAX_PAGE_AGE_MS = 7 * 24 * 60 * 60 * 1000;

const PRECACHE_STATIC = [
  '/offline.html',
  '/manifest.webmanifest',
  '/favicon.svg',
  '/favicon-16x16.png',
  '/favicon-32x32.png',
  '/apple-touch-icon.png',
  '/icon-192.png',
  '/icon-512.png',
  '/icon-maskable-512.png',
  '/logo.svg',
  '/logo-mark.svg',
  '/logo-512.png',
];

const STATIC_PATHS = new Set([
  '/offline.html',
  '/manifest.webmanifest',
  '/favicon.svg',
  '/favicon-16x16.png',
  '/favicon-32x32.png',
  '/apple-touch-icon.png',
  '/icon-192.png',
  '/icon-512.png',
  '/icon-maskable-512.png',
  '/logo.svg',
  '/logo-mark.svg',
  '/logo-512.png',
]);

// Top-level routes that are not a public service detail page. Anything else at
// the root with a single path segment may be a vendor page; only a 200 HTML
// response for such a path is stored, so unknown paths and 404s are not cached.
const RESERVED_ROOTS = new Set([
  'about', 'terms', 'privacy', 'api', 'contact', 'login', 'register', 'forgot',
  'reset', 'verify', 'alerts', 'services', 'groups', 'account', 'manage',
  'monitors', 'users', 'tools', 'notifications', 'offline', 'offline.html',
  'manifest.webmanifest', 'sw.js', 'ping', 'up', 'live', 'robots.txt',
  'sitemap.xml', 'favicon.ico', 'favicon.svg', 'favicon-16x16.png',
  'favicon-32x32.png', 'apple-touch-icon.png', 'icon-192.png', 'icon-512.png',
  'icon-maskable-512.png', 'logo.svg', 'logo-mark.svg', 'logo-512.png',
  'channels', '_nuxt', '_og-static-fonts', 'rss', 'rss.xml', 'rss.json',
]);

function isStaticAsset(url) {
  if (url.pathname.startsWith('/_nuxt/') || url.pathname.startsWith('/channels/')) return true;
  return STATIC_PATHS.has(url.pathname);
}

function isPublicVendorPath(url) {
  const path = url.pathname.replace(/\/+$/, '') || '/';
  if (!path.startsWith('/') || path === '/') return false;
  const segment = path.slice(1);
  if (!segment || segment.includes('/') || segment.includes('.')) return false;
  if (RESERVED_ROOTS.has(segment.toLowerCase())) return false;
  return /^[A-Za-z0-9][A-Za-z0-9_-]*$/.test(segment);
}

function cacheable(response) {
  if (!response || !response.ok || response.status !== 200) return false;
  if (response.type !== 'basic' || response.redirected) return false;
  if (response.headers.has('set-cookie')) return false;
  return true;
}

function cacheableHtml(response) {
  if (!cacheable(response)) return false;
  const type = response.headers.get('content-type') || '';
  return type.toLowerCase().includes('text/html');
}

async function precacheShell(cache) {
  const queue = [];
  const seen = new Set();

  try {
    const listResponse = await fetch('/_nuxt/pwa-assets.json', {
      cache: 'no-store',
      credentials: 'same-origin',
    });
    if (listResponse.ok) {
      const list = await listResponse.json();
      if (Array.isArray(list)) {
        for (const item of list) {
          if (typeof item === 'string' && item.startsWith('/_nuxt/')) queue.push(item);
        }
      }
    }
  } catch (e) {}

  if (!queue.length) {
    try {
      const response = await fetch('/', { cache: 'reload', credentials: 'same-origin' });
      if (!response.ok) return;
      const html = await response.text();
      const matchAssets = html.match(/\/_nuxt\/[A-Za-z0-9._~-]+(?:\/[A-Za-z0-9._~-]+)*\.(?:js|css)/g) || [];
      for (const item of matchAssets) queue.push(item);
    } catch (e) {
      return;
    }
  }

  while (queue.length) {
    const path = queue.shift();
    if (!path || seen.has(path)) continue;
    seen.add(path);
    try {
      const response = await fetch(path, { credentials: 'same-origin' });
      if (!response.ok) continue;
      const type = (response.headers.get('content-type') || '').toLowerCase();
      if (type.includes('text/css')) {
        const css = await response.clone().text();
        const urls = css.match(/url\(\s*['"]?([^)'"]+?\.(?:woff2?|ttf|otf|eot))['"]?\s*\)/g) || [];
        for (const raw of urls) {
          const inner = raw.replace(/^url\(\s*['"]?/, '').replace(/['"]?\s*\)$/, '');
          try {
            const resolved = new URL(inner, new URL(path, self.location.origin)).pathname;
            if (resolved.startsWith('/_nuxt/') && !seen.has(resolved)) queue.push(resolved);
          } catch (e) {}
        }
      }
      await cache.put(path, response);
    } catch (e) {}
  }
}

self.addEventListener('install', (event) => {
  event.waitUntil((async () => {
    const cache = await caches.open(SHELL_CACHE);
    await cache.addAll(PRECACHE_STATIC);
    await precacheShell(cache);
    await self.skipWaiting();
  })());
});

self.addEventListener('activate', (event) => {
  event.waitUntil((async () => {
    const keep = new Set([SHELL_CACHE, PAGES_CACHE]);
    const keys = await caches.keys();
    await Promise.all(
      keys
        .filter((key) => key.startsWith(CACHE_PREFIX) && !keep.has(key))
        .map((key) => caches.delete(key)),
    );
    await self.clients.claim();
  })());
});

async function handleStatic(event, request, url) {
  const cache = await caches.open(SHELL_CACHE);
  const cached = await cache.match(url.pathname);
  if (cached) return cached;

  try {
    const response = await fetch(request);
    if (cacheable(response)) {
      const copy = response.clone();
      event.waitUntil(cache.put(url.pathname, copy).catch(() => {}));
    }
    return response;
  } catch (e) {
    return new Response('', { status: 503, statusText: 'Offline' });
  }
}

async function trimPages(cache) {
  const keys = await cache.keys();
  if (keys.length <= MAX_PAGE_ENTRIES) return;
  const entries = [];
  for (const request of keys) {
    const response = await cache.match(request);
    const at = Number(response && response.headers.get('x-dr-cached-at')) || 0;
    entries.push({ request, at });
  }
  entries.sort((a, b) => a.at - b.at);
  const excess = entries.slice(0, entries.length - MAX_PAGE_ENTRIES);
  await Promise.all(excess.map((entry) => cache.delete(entry.request)));
}

async function storePage(cache, key, response) {
  const body = await response.arrayBuffer();
  const headers = new Headers(response.headers);
  headers.set('x-dr-cached-at', String(Date.now()));
  headers.delete('set-cookie');
  const stored = new Response(body, {
    status: response.status,
    statusText: response.statusText,
    headers,
  });
  await cache.put(key, stored);
  await trimPages(cache);
}

async function revalidateVendorPage(cache, key, url) {
  try {
    const response = await fetch(url.href, {
      credentials: 'same-origin',
      cache: 'no-store',
      headers: { accept: 'text/html' },
    });
    if (cacheableHtml(response)) {
      await storePage(cache, key, response);
    } else if (response.status === 404) {
      await cache.delete(key);
    }
  } catch (e) {}
}

async function withStaleMarker(response, cachedAt) {
  const iso = new Date(cachedAt || Date.now()).toISOString();
  const html = await response.text();
  const inject =
    '<meta name="dr-sw-cache" content="stale">' +
    '<meta name="dr-sw-cached-at" content="' + iso + '">';
  const marked = html.replace(/<head([^>]*)>/i, '<head$1>' + inject);
  const body = marked === html ? inject + html : marked;
  const headers = new Headers(response.headers);
  headers.delete('content-length');
  headers.delete('etag');
  headers.set('cache-control', 'no-store');
  headers.set('x-dr-sw-cache', 'stale');
  headers.set('x-dr-sw-cached-at', iso);
  return new Response(body, {
    status: response.status,
    statusText: response.statusText,
    headers,
  });
}

async function offlineFallback() {
  const cache = await caches.open(SHELL_CACHE);
  const cached = await cache.match('/offline.html');
  if (cached) return cached;
  return new Response(
    '<!doctype html><title>Offline - DownRadar</title><h1>You are offline</h1>' +
      '<p>This page has not been saved on this device. Check your connection and try again.</p>',
    { status: 503, headers: { 'content-type': 'text/html; charset=utf-8' } },
  );
}

async function handleVendorNavigation(event, request, url) {
  const key = new URL(url.pathname, self.location.origin).toString();
  const cache = await caches.open(PAGES_CACHE);
  const cached = await cache.match(key);

  if (cached) {
    const cachedAt = Number(cached.headers.get('x-dr-cached-at')) || 0;
    if (cachedAt && Date.now() - cachedAt <= MAX_PAGE_AGE_MS) {
      event.waitUntil(revalidateVendorPage(cache, key, url));
      return withStaleMarker(cached, cachedAt);
    }
    await cache.delete(key);
  }

  try {
    const response = await fetch(request);
    if (cacheableHtml(response)) {
      await storePage(cache, key, response.clone());
    } else if (response.status === 404) {
      await cache.delete(key);
    }
    return response;
  } catch (e) {
    return offlineFallback();
  }
}

async function handleNavigation(event, request, url) {
  if (isPublicVendorPath(url)) return handleVendorNavigation(event, request, url);
  try {
    return await fetch(request);
  } catch (e) {
    return offlineFallback();
  }
}

self.addEventListener('fetch', (event) => {
  const request = event.request;
  if (request.method !== 'GET') return;

  const url = new URL(request.url);
  if (url.origin !== self.location.origin) return;
  if (url.pathname === '/sw.js') return;
  if (url.pathname.startsWith('/api/')) return;
  if (url.pathname === '/live' || url.pathname.startsWith('/live/')) return;

  if (isStaticAsset(url)) {
    event.respondWith(handleStatic(event, request, url));
    return;
  }
  if (request.mode === 'navigate') {
    event.respondWith(handleNavigation(event, request, url));
  }
});

async function invalidatePages(message) {
  let cache;
  try {
    cache = await caches.open(PAGES_CACHE);
  } catch (e) {
    return;
  }

  if (message && message.resync) {
    const keys = await cache.keys();
    await Promise.all(keys.map((key) => cache.delete(key)));
    return;
  }
  if (!message || !message.slug) return;
  const slug = String(message.slug).replace(/^\/+|\/+$/g, '');
  if (!slug || slug.includes('/')) return;
  const key = new URL('/' + slug, self.location.origin).toString();
  await cache.delete(key);
  await cache.delete(key + '/');
}

self.addEventListener('message', (event) => {
  const message = event.data || {};
  if (message.type === 'live-event') {
    event.waitUntil(invalidatePages(message));
  }
});

self.addEventListener('push', (event) => {
  let payload = {};
  try {
    payload = event.data ? event.data.json() : {};
  } catch (e) {
    payload = { title: 'DownRadar', body: event.data ? event.data.text() : '' };
  }
  const title = payload.title || 'DownRadar';
  const url = payload.url || '/';
  event.waitUntil(
    self.registration.showNotification(title, {
      body: payload.body || '',
      icon: '/icon-192.png',
      badge: '/icon-192.png',
      tag: payload.tag || 'downradar',
      renotify: Boolean(payload.tag),
      data: { url: url, status: payload.status || '', service: payload.service || '' },
    }),
  );
});

self.addEventListener('notificationclick', (event) => {
  event.notification.close();
  const data = event.notification.data || {};
  let target;
  try {
    const parsed = new URL(data.url || '/', self.location.origin);
    target = parsed.origin === self.location.origin
      ? parsed
      : new URL(parsed.pathname + parsed.search + parsed.hash, self.location.origin);
  } catch (e) {
    target = new URL('/', self.location.origin);
  }
  event.waitUntil((async () => {
    const windows = await self.clients.matchAll({ type: 'window', includeUncontrolled: true });
    for (const client of windows) {
      let targetClient = client;
      try {
        const focused = await client.focus();
        if (focused) targetClient = focused;
      } catch (e) {}
      try {
        const current = new URL(targetClient.url);
        if (current.pathname === target.pathname && current.search === target.search) return;
        if ('navigate' in targetClient) {
          const navigated = await targetClient.navigate(target.href);
          if (navigated) return;
        }
      } catch (e) {}
    }
    if (self.clients.openWindow) await self.clients.openWindow(target.href);
  })());
});
`

export function renderServiceWorker(version: string): string {
  return WORKER_SOURCE.replace('__DR_VERSION__', JSON.stringify(version || 'dev'))
}
