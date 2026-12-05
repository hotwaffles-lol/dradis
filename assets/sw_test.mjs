// Tests for the service worker (sw.js), run by `make test-js` with Node's built-in test runner.
// No npm packages: node:test, node:assert and node:vm only.
//
// sw.js is a classic worker script, so it is loaded into a fresh vm context per test with a
// stub `self`. Request, Response and Headers are Node's own, which behave like the browser's
// (bodies can be read once, headers parse the same way). Only what Node lacks is stubbed: an
// in-memory Cache Storage, fetch, clients and the registration. The stubs model the parts of
// those APIs sw.js uses; the real browser behaviour is checked by hand (plan, task 8). This
// file sits outside the embedded directories, so it is never served.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

const source = readFileSync(new URL('./sw.js', import.meta.url), 'utf8');

const ORIGIN = 'https://dradis.example';
const SCOPE = ORIGIN + '/dradis/';
const CACHE = 'dradis-v1 ' + SCOPE;
const CSP = "default-src 'self'";

// A Response with the read-only fields fetch would set (url, type, redirected; status 0 for
// an opaque redirect). Node's clone() doesn't copy fields set this way, but a browser's does,
// so clone is patched to keep them.
function response(body, { status = 200, headers = {}, url = SCOPE, type = 'basic',
  redirected = false } = {}) {
  const res = new Response(status === 0 ? null : body,
    { status: status === 0 ? 200 : status, headers });
  return withFields(res, { url, type, redirected, status });
}

function withFields(res, fields) {
  const clone = res.clone.bind(res);
  for (const [name, value] of Object.entries(fields)) {
    Object.defineProperty(res, name, { value });
  }
  Object.defineProperty(res, 'clone', { value: () => withFields(clone(), fields) });
  return res;
}

// page is a fresh copy of the home page, as internal/web sends it.
function page(body, { owner = 'owner', assets = [], headers = {}, ...rest } = {}) {
  return response(body, {
    headers: {
      'Content-Type': 'text/html; charset=utf-8',
      'Content-Security-Policy': CSP,
      'Dradis-Cache-Owner': owner,
      'Dradis-Assets': assets.map((a) => '/dradis/static/' + a).join(', '),
      ...headers,
    },
    ...rest,
  });
}

function asset(name) {
  return SCOPE + 'static/' + name;
}

// A Cache holding responses by URL, handing out clones as the real one does.
class StubCache {
  constructor(worker) {
    this.worker = worker;
    this.entries = new Map();
  }
  async match(request, options) {
    assert.equal(options?.ignoreVary, true, 'match must ignore Vary');
    const hit = this.entries.get(typeof request === 'string' ? request : request.url);
    return hit ? hit.clone() : undefined;
  }
  async put(request, res) {
    this.entries.set(typeof request === 'string' ? request : request.url, res.clone());
  }
  // All or nothing, like the real addAll.
  async addAll(urls) {
    const fetched = [];
    for (const url of urls) {
      const res = await this.worker.context.fetch(url);
      if (!res.ok) {
        throw new TypeError('addAll: ' + url + ' returned ' + res.status);
      }
      fetched.push([url, res]);
    }
    for (const [url, res] of fetched) {
      this.entries.set(url, res);
    }
  }
  async keys() {
    return [...this.entries.keys()].map((url) => new Request(url));
  }
  async delete(url) {
    return this.entries.delete(url);
  }
}

// loadWorker runs sw.js against stub worker globals. routes maps a URL to a function returning
// its response (or a promise); anything else fails like an offline network.
function loadWorker(routes = {}) {
  const listeners = {};
  const worker = {
    listeners,
    routes,
    fetched: [],
    warnings: [],
    unregistered: false,
    claimed: false,
    caches: new Map(),
    storageBroken: false,
  };
  const caches = {
    // Like the real one: looks in the named cache only, and never creates it.
    async match(request, options) {
      if (worker.storageBroken) {
        throw new DOMException('storage unavailable', 'UnknownError');
      }
      assert.ok(options?.cacheName, 'match must name the cache');
      return worker.caches.get(options.cacheName)?.match(request, options);
    },
    async open(name) {
      if (worker.storageBroken) {
        throw new DOMException('storage unavailable', 'UnknownError');
      }
      if (!worker.caches.has(name)) {
        worker.caches.set(name, new StubCache(worker));
      }
      return worker.caches.get(name);
    },
    async delete(name) {
      return worker.caches.delete(name);
    },
    async keys() {
      return [...worker.caches.keys()];
    },
  };
  async function fetch(input, init) {
    const url = typeof input === 'string' ? input : input.url;
    worker.fetched.push({ url, init });
    const route = worker.routes[url];
    if (!route) {
      throw new TypeError('Failed to fetch');
    }
    return route();
  }
  const self = {
    addEventListener(type, listener) {
      listeners[type] = listener;
    },
    skipWaiting: async () => {},
    clients: { claim: async () => { worker.claimed = true; } },
    registration: {
      scope: SCOPE,
      unregister: async () => {
        worker.unregistered = true;
        return true;
      },
    },
  };
  const console = { warn: (...args) => worker.warnings.push(args.join(' ')) };
  worker.context = vm.createContext({ self, console, caches, fetch, URL, Request, Response,
    Headers, Promise, Set, TypeError, DOMException });
  vm.runInContext(source, worker.context, { filename: 'sw.js' });
  return worker;
}

// dispatch calls the listener for type with a stub event, and waits for everything passed to
// waitUntil and respondWith, as the browser would. It returns what respondWith received.
async function dispatch(worker, type, fields = {}) {
  const pending = [];
  let responded;
  const event = {
    ...fields,
    waitUntil: (promise) => pending.push(promise),
    respondWith: (promise) => {
      responded = Promise.resolve(promise);
      pending.push(responded);
    },
  };
  worker.listeners[type](event);
  const settled = await Promise.allSettled(pending);
  const failure = settled.find((s) => s.status === 'rejected' && s.reason !== undefined);
  return { responded, failure };
}

function navigation(url = SCOPE, method = 'GET') {
  return { request: { url, method, mode: 'navigate' } };
}

function subresource(url, method = 'GET') {
  return { request: new Request(url, { method }) };
}

// seed puts a saved page (and assets) straight into the cache.
async function seed(worker, { body = 'saved', owner = 'owner', assets = [] } = {}) {
  const cache = await worker.context.caches.open(CACHE);
  for (const name of assets) {
    await cache.put(asset(name), response('asset ' + name, { url: asset(name) }));
  }
  await cache.put(SCOPE, page(body, { owner, assets }));
  return cache;
}

function cache(worker) {
  return worker.caches.get(CACHE);
}

async function savedBody(worker) {
  const hit = await cache(worker)?.match(SCOPE, { ignoreVary: true });
  return hit ? hit.text() : undefined;
}

function cachedURLs(worker) {
  return [...(cache(worker)?.entries.keys() ?? [])].sort();
}

function assetRoutes(...names) {
  return Object.fromEntries(names.map((n) => [asset(n),
    () => response('asset ' + n, { url: asset(n) })]));
}

// --- classify (pure) ---------------------------------------------------------------------

test('classify stores only a plain 200 HTML page for the scope URL with both headers', () => {
  const { context } = loadWorker();
  const classify = (res) => vm.runInContext('classify', context)(res, SCOPE);
  assert.equal(classify(page('x')), 'store');
  assert.equal(classify(page('x', { headers: { 'Content-Type': 'TEXT/HTML' } })), 'store');

  const keep = {
    '500': page('x', { status: 500 }),
    '421': page('x', { status: 421 }),
    '503': page('x', { status: 503 }),
    redirected: page('x', { redirected: true }),
    'wrong URL': page('x', { url: SCOPE + '?q=1' }),
    'opaque type': page('x', { type: 'opaque' }),
    'cors type': page('x', { type: 'cors' }),
    'not HTML': page('x', { headers: { 'Content-Type': 'application/json' } }),
    'no owner': response('x', { headers: { 'Content-Type': 'text/html', 'Dradis-Assets': '' } }),
    'no assets': response('x', {
      headers: { 'Content-Type': 'text/html', 'Dradis-Cache-Owner': 'owner' } }),
  };
  for (const [name, res] of Object.entries(keep)) {
    assert.equal(classify(res), 'keep', name);
  }
  assert.equal(classify(response('', { status: 401 })), 'signed-out');
  assert.equal(classify(response('', { status: 0, type: 'opaqueredirect' })), 'signed-out');
  assert.equal(classify(response('', { status: 404 })), 'gone');
  assert.equal(classify(response('', { status: 410 })), 'gone');
});

test('assetURLs keeps only URLs under the scope static directory', () => {
  const { context } = loadWorker();
  const assetURLs = vm.runInContext('assetURLs', context);
  const header = '/dradis/static/a.1.css, /dradis/static/icons/b.2.png,' +
    ' /static/c.css, https://evil.example/dradis/static/d.css, /dradis/sw.js, , ' +
    '/dradis/static/../templates/x';
  assert.deepEqual([...assetURLs(header, SCOPE)],
    [asset('a.1.css'), asset('icons/b.2.png')]);
  assert.deepEqual([...assetURLs(null, SCOPE)], []);
});

// --- navigation --------------------------------------------------------------------------

test('a saved page is served at once, unchanged, without waiting for the network', async () => {
  // The refresh never answers; the navigation must not wait for it.
  const worker = loadWorker({ [SCOPE]: () => new Promise(() => {}) });
  await seed(worker, { body: 'saved' });
  const pending = [];
  let responded;
  worker.listeners.fetch({
    ...navigation(),
    waitUntil: (p) => pending.push(p),
    respondWith: (p) => { responded = p; },
  });
  const res = await responded;
  assert.equal(await res.text(), 'saved');
  assert.equal(res.headers.get('Content-Security-Policy'), CSP, 'CSP kept');
  assert.equal(worker.fetched.length, 1, 'a background refresh was started');
});

test('the background refresh replaces the saved page for next time', async () => {
  const worker = loadWorker({ [SCOPE]: () => page('fresh'), ...assetRoutes('a.css') });
  await seed(worker, { body: 'saved' });
  const { responded } = await dispatch(worker, 'fetch', navigation());
  assert.equal(await (await responded).text(), 'saved');
  assert.equal(await savedBody(worker), 'fresh');
  assert.equal(worker.fetched[0].init?.redirect, 'manual', 'redirects not followed');
});

test('with nothing saved, the network response is shown and stored', async () => {
  const worker = loadWorker({ [SCOPE]: () => page('fresh', { assets: ['a.css'] }),
    ...assetRoutes('a.css') });
  const { responded } = await dispatch(worker, 'fetch', navigation());
  assert.equal(await (await responded).text(), 'fresh', 'body still readable after clone');
  assert.equal(await savedBody(worker), 'fresh');
  assert.deepEqual(cachedURLs(worker), [SCOPE, asset('a.css')].sort());
});

test('install stores the page, so the next visit is served from the cache', async () => {
  const worker = loadWorker({ [SCOPE]: () => page('installed', { assets: ['a.css'] }),
    ...assetRoutes('a.css') });
  await dispatch(worker, 'install');
  assert.equal(await savedBody(worker), 'installed');
  assert.deepEqual(cachedURLs(worker), [SCOPE, asset('a.css')].sort());
});

test('install succeeds offline', async () => {
  const worker = loadWorker();
  const { failure } = await dispatch(worker, 'install');
  assert.equal(failure, undefined);
  assert.equal(await savedBody(worker), undefined);
  assert.equal(worker.warnings.length, 1);
});

test('other requests are left to the network', async () => {
  const worker = loadWorker();
  await seed(worker);
  for (const fields of [
    navigation(SCOPE + '?q=1'),
    navigation(SCOPE + 'other'),
    navigation(ORIGIN + '/'),
    navigation(SCOPE, 'POST'),
    subresource(ORIGIN + '/static/a.css'),
    subresource('https://other.example/dradis/static/a.css'),
    subresource(SCOPE + 'healthz'),
    subresource(asset('a.css'), 'POST'),
  ]) {
    const { responded } = await dispatch(worker, 'fetch', fields);
    assert.equal(responded, undefined, fields.request.method + ' ' + fields.request.url);
  }
});

// --- assets ------------------------------------------------------------------------------

test('cached assets are served from the cache, others from the network', async () => {
  const worker = loadWorker(assetRoutes('new.css'));
  await seed(worker, { assets: ['old.css'] });
  let { responded } = await dispatch(worker, 'fetch', subresource(asset('old.css')));
  assert.equal(await (await responded).text(), 'asset old.css');
  assert.equal(worker.fetched.length, 0, 'no network for a cached asset');

  ({ responded } = await dispatch(worker, 'fetch', subresource(asset('new.css'))));
  assert.equal(await (await responded).text(), 'asset new.css');
});

test('only assets not already cached are downloaded', async () => {
  const worker = loadWorker({ [SCOPE]: () => page('fresh', { assets: ['a.css', 'b.js'] }),
    ...assetRoutes('a.css', 'b.js') });
  await seed(worker, { assets: ['a.css'] });
  await dispatch(worker, 'install');
  assert.deepEqual(worker.fetched.map((f) => f.url).sort(), [SCOPE, asset('b.js')].sort());
});

test('assets the new page no longer lists are pruned', async () => {
  const worker = loadWorker({ [SCOPE]: () => page('fresh', { assets: ['new.css'] }),
    ...assetRoutes('new.css') });
  await seed(worker, { assets: ['old.css'] });
  await dispatch(worker, 'install');
  assert.deepEqual(cachedURLs(worker), [SCOPE, asset('new.css')].sort());
});

test('a failed asset download leaves the saved page and its assets intact', async () => {
  const worker = loadWorker({ [SCOPE]: () => page('fresh', { assets: ['missing.css'] }) });
  await seed(worker, { body: 'saved', assets: ['old.css'] });
  await dispatch(worker, 'install');
  assert.equal(await savedBody(worker), 'saved');
  assert.deepEqual(cachedURLs(worker), [SCOPE, asset('old.css')].sort());
  assert.equal(worker.warnings.length, 1);
});

// --- ownership and status ----------------------------------------------------------------

test('a page for a different owner wipes the cache before it is stored', async () => {
  const worker = loadWorker({ [SCOPE]: () => page('B', { owner: 'B', assets: ['a.css'] }),
    ...assetRoutes('a.css') });
  await seed(worker, { body: 'A', owner: 'A', assets: ['a.css'] });
  await dispatch(worker, 'install');
  assert.equal(await savedBody(worker), 'B');
  // a.css was listed by both pages, so only a wipe makes it download again.
  assert.ok(worker.fetched.some((f) => f.url === asset('a.css')), 'cache was wiped');
});

for (const [name, res] of [
  ['401', () => response('', { status: 401 })],
  ['a redirect', () => response('', { status: 0, type: 'opaqueredirect' })],
]) {
  test('not signed in (' + name + ') wipes the saved page', async () => {
    const worker = loadWorker({ [SCOPE]: res });
    await seed(worker, { assets: ['a.css'] });
    await dispatch(worker, 'install');
    assert.equal(cache(worker), undefined);
    assert.equal(worker.unregistered, false);
  });
}

for (const status of [404, 410]) {
  test(status + ' means DRADIS moved: wipe and unregister', async () => {
    const worker = loadWorker({ [SCOPE]: () => response('', { status }) });
    await seed(worker);
    await dispatch(worker, 'install');
    assert.equal(cache(worker), undefined);
    assert.equal(worker.unregistered, true);
  });
}

for (const status of [500, 503, 421]) {
  test(status + ' leaves the saved page alone', async () => {
    const worker = loadWorker({ [SCOPE]: () => page('error', { status }) });
    await seed(worker, { body: 'saved', assets: ['a.css'] });
    await dispatch(worker, 'install');
    assert.equal(await savedBody(worker), 'saved');
    assert.deepEqual(cachedURLs(worker), [SCOPE, asset('a.css')].sort());
    assert.equal(worker.unregistered, false);
    assert.equal(worker.warnings.length, 1);
  });
}

test('a 404 with nothing saved shows the 404 and unregisters', async () => {
  const worker = loadWorker({ [SCOPE]: () => response('not here', { status: 404 }) });
  const { responded, failure } = await dispatch(worker, 'fetch', navigation());
  assert.equal(failure, undefined);
  assert.equal((await responded).status, 404);
  assert.equal(cache(worker), undefined);
  assert.equal(worker.unregistered, true);
});

// --- storage errors ----------------------------------------------------------------------

test('reading the cache never creates it', async () => {
  const worker = loadWorker(assetRoutes('a.css'));
  const { responded } = await dispatch(worker, 'fetch', subresource(asset('a.css')));
  assert.equal(await (await responded).text(), 'asset a.css');
  await dispatch(worker, 'fetch', navigation());
  assert.deepEqual([...worker.caches.keys()], []);
});

test('a storage error falls back to the network', async () => {
  const worker = loadWorker({ [SCOPE]: () => page('fresh'), ...assetRoutes('a.css') });
  worker.storageBroken = true;
  let { responded, failure } = await dispatch(worker, 'fetch', navigation());
  assert.equal(failure, undefined);
  assert.equal(await (await responded).text(), 'fresh');
  ({ responded, failure } = await dispatch(worker, 'fetch', subresource(asset('a.css'))));
  assert.equal(failure, undefined);
  assert.equal(await (await responded).text(), 'asset a.css');
  assert.ok(worker.warnings.length > 0, 'the storage error is logged');
});

test('an offline refresh leaves the saved page alone', async () => {
  const worker = loadWorker();
  await seed(worker, { body: 'saved' });
  const { responded } = await dispatch(worker, 'fetch', navigation());
  assert.equal(await (await responded).text(), 'saved');
  assert.equal(await savedBody(worker), 'saved');
});

test('overlapping refreshes are stored one at a time, the later one last', async () => {
  let releaseSlow;
  const slow = new Promise((resolve) => { releaseSlow = resolve; });
  const pages = [page('first', { assets: ['slow.css'] }), page('second', { assets: ['b.css'] })];
  const worker = loadWorker({
    [SCOPE]: () => pages.shift(),
    [asset('slow.css')]: async () => {
      await slow;
      return response('slow', { url: asset('slow.css') });
    },
    ...assetRoutes('b.css'),
  });
  const first = dispatch(worker, 'install');
  const second = dispatch(worker, 'install');
  // Let the second refresh get as far as it can while the first is stuck on its asset.
  await new Promise((resolve) => setTimeout(resolve, 20));
  assert.ok(!worker.fetched.some((f) => f.url === asset('b.css')),
    'second store started before the first finished');
  releaseSlow();
  await Promise.all([first, second]);
  assert.equal(await savedBody(worker), 'second');
  assert.deepEqual(cachedURLs(worker), [SCOPE, asset('b.css')].sort());
});

// --- activate ----------------------------------------------------------------------------

test('activate deletes only older versions of this scope\'s cache', async () => {
  const worker = loadWorker();
  for (const name of [CACHE, 'dradis-v0 ' + SCOPE, 'dradis-v1 ' + ORIGIN + '/',
    'dradis-v1 ' + ORIGIN + '/other/', 'another-app', 'dradis-v0 ' + ORIGIN + '/',
    'another-app ' + SCOPE]) {
    await worker.context.caches.open(name);
  }
  await dispatch(worker, 'activate');
  assert.deepEqual([...worker.caches.keys()].sort(), [CACHE, 'dradis-v1 ' + ORIGIN + '/',
    'dradis-v1 ' + ORIGIN + '/other/', 'another-app', 'dradis-v0 ' + ORIGIN + '/',
    'another-app ' + SCOPE].sort());
  assert.equal(worker.claimed, true);
});
