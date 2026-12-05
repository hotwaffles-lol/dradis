// DRADIS service worker: keeps the last page and its assets so DRADIS opens instantly and
// works offline (docs/design.md, "Page load" and "Cache ownership").
//
// It is served from the base path (internal/web), so its scope is the base path. It runs
// under the same CSP as the pages, which makes importScripts a Trusted Types sink: keep it a
// single classic script with no imports. The logic is in small pure functions; the Cache and
// fetch calls around them are kept thin. Tests: sw_test.mjs.
//
// What it does:
//   - A navigation to the scope URL itself is answered from the cache at once if there is a
//     saved page, and the page is refreshed in the background for next time.
//   - Assets under <scope>static/ are answered from the cache, falling back to the network.
//   - Everything else goes to the network untouched.
//   - Each fresh copy of the page is classified (see classify) and stored, wiped, or ignored.
//
// Recovery if a worker or cache goes bad: see internal/web/AGENTS.md, "Service worker".

'use strict';

// Bump to start every user with an empty cache; activate deletes caches with older versions.
const CACHE_VERSION = 'dradis-v1';
const CACHE_PREFIX = 'dradis-';

// Response headers set by internal/web (pageCacheHeaders); keep the names in step.
const OWNER_HEADER = 'Dradis-Cache-Owner';
const ASSETS_HEADER = 'Dradis-Assets';

// Assets live under <scope>static/ (internal/web's static route); only they are cached.
const STATIC_DIR = 'static/';

// What to do with a fresh copy of the page.
const STORE = 'store'; // a page for the cache
const SIGNED_OUT = 'signed-out'; // not signed in: wipe the stored copy
const GONE = 'gone'; // DRADIS no longer lives at this URL: wipe and unregister
const KEEP = 'keep'; // a server error or something unexpected: leave the cache alone

// The cache is named after the scope as well as the version: Cache Storage is shared by the
// whole origin, so two DRADIS instances on one host (or another app) must never share or
// prune each other's entries.
function cacheName(scope) {
  return CACHE_VERSION + ' ' + scope;
}

// isOldCache reports whether name is an earlier version of this scope's cache. Caches of
// other apps and other scopes are never touched.
function isOldCache(name, scope) {
  return name.startsWith(CACHE_PREFIX) && name.endsWith(' ' + scope) &&
    name !== cacheName(scope);
}

function mediaType(contentType) {
  return (contentType || '').split(';')[0].trim().toLowerCase();
}

// classify decides what a fresh copy of the scope URL means. Only a plain, same-origin 200
// HTML response for the scope URL itself, carrying both cache headers, is stored: anything
// redirected or rewritten could be a different page (a sign-in form, say).
function classify(response, scope) {
  if (response.type === 'opaqueredirect' || response.status === 401) {
    return SIGNED_OUT;
  }
  if (response.status === 404 || response.status === 410) {
    return GONE;
  }
  if (response.type === 'basic' && !response.redirected && response.status === 200 &&
      response.url === scope && mediaType(response.headers.get('Content-Type')) === 'text/html' &&
      response.headers.has(OWNER_HEADER) && response.headers.has(ASSETS_HEADER)) {
    return STORE;
  }
  return KEEP;
}

// assetURLs parses the Dradis-Assets header into absolute URLs, keeping only same-origin URLs
// under <scope>static/, so a bad header can't make the worker cache anything else.
function assetURLs(header, scope) {
  const prefix = scope + STATIC_DIR;
  const urls = [];
  for (const part of (header || '').split(',')) {
    const trimmed = part.trim();
    if (trimmed === '') {
      continue;
    }
    const url = new URL(trimmed, scope).href;
    if (url.startsWith(prefix)) {
      urls.push(url);
    }
  }
  return urls;
}

// isAsset reports whether a request URL is one the worker may answer from its cache.
function isAsset(url, scope) {
  return url.startsWith(scope + STATIC_DIR);
}

// Stores run one at a time: overlapping refreshes (several tabs, a deploy) would otherwise
// interleave their wipe, add, put and prune steps and could leave a page without its assets.
let queue = Promise.resolve();

// serialise runs task after every earlier one. The returned promise carries task's own
// result or error to the caller; the queue itself continues past a failure.
function serialise(task) {
  const run = queue.then(task);
  queue = run.catch(() => {});
  return run;
}

// store saves a page and its assets. The order matters, so a worker killed between any two
// steps (iOS suspends background apps quickly) leaves a usable cache: wipe on an owner change
// first, then add the missing assets (all or nothing), then the page, then prune.
async function store(response, scope) {
  const name = cacheName(scope);
  let cache = await caches.open(name);
  const saved = await cache.match(scope, { ignoreVary: true });
  if (saved && saved.headers.get(OWNER_HEADER) !== response.headers.get(OWNER_HEADER)) {
    await caches.delete(name);
    cache = await caches.open(name);
  }
  const listed = assetURLs(response.headers.get(ASSETS_HEADER), scope);
  const have = new Set((await cache.keys()).map((request) => request.url));
  // Hashed URLs never change content, so only new ones are downloaded.
  await cache.addAll(listed.filter((url) => !have.has(url)));
  await cache.put(scope, response);
  const keep = new Set(listed);
  for (const url of have) {
    if (url !== scope && !keep.has(url)) {
      await cache.delete(url);
    }
  }
}

async function wipe(scope) {
  await caches.delete(cacheName(scope));
}

// handle acts on a fresh copy of the page. It never rejects: a failure is logged, and the
// saved copy stays as it was.
async function handle(response, scope) {
  const action = classify(response, scope);
  try {
    switch (action) {
      case STORE:
        await serialise(() => store(response, scope));
        return;
      case SIGNED_OUT:
        await serialise(() => wipe(scope));
        return;
      case GONE:
        await serialise(() => wipe(scope));
        await self.registration.unregister();
        return;
      default:
        console.warn('DRADIS: page refresh returned status ' + response.status +
          '; keeping the saved page.');
    }
  } catch (err) {
    console.warn('DRADIS: could not update the saved page (' + action + ').', err);
  }
}

// refresh fetches the page and acts on it. Redirects aren't followed, so a redirect away
// from the page (to sign-in, in chunk 3) is seen as one rather than as the page it leads to.
// It never rejects; offline, the saved copy simply stays.
async function refresh(scope) {
  let response;
  try {
    response = await fetch(scope, { redirect: 'manual' });
  } catch (err) {
    console.warn('DRADIS: page refresh failed (offline?); keeping the saved page.', err);
    return;
  }
  await handle(response, scope);
}

// lookup finds request in this scope's cache. caches.match, unlike caches.open, never creates
// the cache, so a request just after a wipe can't bring back an empty one that nothing would
// delete. A storage error counts as a miss: a broken cache must not stop DRADIS loading online.
async function lookup(request, scope) {
  try {
    return await caches.match(request, { cacheName: cacheName(scope), ignoreVary: true });
  } catch (err) {
    console.warn('DRADIS: could not read the saved copy; using the network.', err);
    return undefined;
  }
}

// navigate answers a navigation to the scope URL. It returns the response to show and a
// promise for the background work, which the caller hands to waitUntil.
async function navigate(request, scope) {
  const saved = await lookup(scope, scope);
  if (saved) {
    // Exactly as stored, headers (and so its CSP) included.
    return { response: saved, background: refresh(scope) };
  }
  const response = await fetch(request);
  // Cloned before the browser reads the body.
  return { response, background: handle(response.clone(), scope) };
}

async function fromCache(request, scope) {
  return (await lookup(request, scope)) || fetch(request);
}

// Store the page at install, so the next visit is already served from the cache. Take over
// at once rather than waiting for every tab to close, so a fixed worker reaches users on
// their next navigation.
self.addEventListener('install', (event) => {
  const scope = self.registration.scope;
  event.waitUntil(Promise.all([self.skipWaiting(), refresh(scope)]));
});

self.addEventListener('activate', (event) => {
  const scope = self.registration.scope;
  event.waitUntil((async () => {
    for (const name of await caches.keys()) {
      if (isOldCache(name, scope)) {
        await caches.delete(name);
      }
    }
    await self.clients.claim();
  })());
});

self.addEventListener('fetch', (event) => {
  const request = event.request;
  const scope = self.registration.scope;
  if (request.method !== 'GET') {
    return;
  }
  // A URL with a query string isn't the scope URL, so it goes to the network.
  if (request.mode === 'navigate' && request.url === scope) {
    const result = navigate(request, scope);
    event.respondWith(result.then((r) => r.response));
    // A failed navigation (offline with nothing saved) already reaches the browser through
    // respondWith, as a network error; there's no background work to wait for.
    event.waitUntil(result.then((r) => r.background, () => undefined));
    return;
  }
  if (request.mode !== 'navigate' && isAsset(request.url, scope)) {
    event.respondWith(fromCache(request, scope));
  }
});
