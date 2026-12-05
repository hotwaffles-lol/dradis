// Tests for the service worker (sw.js), run by `make test-js` with Node's built-in test runner.
// No npm packages: node:test, node:assert and node:vm only.
//
// sw.js is a classic worker script, so it is loaded into a fresh vm context per test with a
// stub `self` that records event listeners. Request, Response and Headers are Node's own,
// which behave like the browser's (bodies can be read once, headers parse the same way).
// Only what Node lacks (caches, clients, the registration) is stubbed. This file sits
// outside the embedded directories, so it is never served.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

const source = readFileSync(new URL('./sw.js', import.meta.url), 'utf8');

// loadWorker runs sw.js against a stub worker global and returns it, with its listeners.
function loadWorker() {
  const listeners = {};
  const calls = { skipWaiting: 0, claim: 0 };
  const self = {
    addEventListener(type, listener) {
      listeners[type] = listener;
    },
    skipWaiting() {
      calls.skipWaiting++;
      return Promise.resolve();
    },
    clients: {
      claim() {
        calls.claim++;
        return Promise.resolve();
      },
    },
  };
  const context = vm.createContext({ self, console, URL, Request, Response, Headers });
  vm.runInContext(source, context, { filename: 'sw.js' });
  return { listeners, calls };
}

// dispatch calls the listener for type with a stub event and waits for everything it passed
// to waitUntil, as the browser would before moving the worker on.
async function dispatch(worker, type, fields = {}) {
  const pending = [];
  const event = { ...fields, waitUntil: (promise) => pending.push(promise) };
  worker.listeners[type](event);
  await Promise.all(pending);
  return event;
}

test('install takes over without waiting for open tabs to close', async () => {
  const worker = loadWorker();
  await dispatch(worker, 'install');
  assert.equal(worker.calls.skipWaiting, 1);
});

test('activate claims already-open pages', async () => {
  const worker = loadWorker();
  await dispatch(worker, 'activate');
  assert.equal(worker.calls.claim, 1);
});
