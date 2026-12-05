// DRADIS service worker: keeps the last page and its assets so DRADIS opens instantly and
// works offline (docs/design.md, "Page load").
//
// It is served from the base path (internal/web), so its scope is the base path. It runs
// under the same CSP as the pages, which makes importScripts a Trusted Types sink: keep it a
// single classic script with no imports.

'use strict';

// Take over at once rather than waiting for every tab to close, so a fixed worker reaches
// users on their next navigation.
self.addEventListener('install', (event) => {
  event.waitUntil(self.skipWaiting());
});

self.addEventListener('activate', (event) => {
  event.waitUntil(self.clients.claim());
});
