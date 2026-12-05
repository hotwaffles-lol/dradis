// DRADIS page script. It must be the first script on the page: it creates the one Trusted
// Types policy the CSP allows ("dradis"), and a second createPolicy with that name throws.
//
// It registers the service worker (assets/sw.js), which keeps the last page for offline use.
// The worker is served from the base path, one level above this file's /static/ directory,
// so its URL and scope come from this module's own URL and no base path is hard-coded.

const workerURL = new URL('../sw.js', import.meta.url);
const scope = new URL('../', import.meta.url);

// register() is a Trusted Types sink: where the browser enforces Trusted Types, it only
// accepts a TrustedScriptURL. This policy is module-private, so no other script can use it,
// and it accepts only the worker's own URL.
function scriptURLPolicy() {
  if (!window.trustedTypes) {
    return null;
  }
  return window.trustedTypes.createPolicy('dradis', {
    createScriptURL(input) {
      const url = new URL(input, document.baseURI);
      if (url.origin !== location.origin || url.pathname !== scope.pathname + 'sw.js' ||
          url.search !== '' || url.hash !== '') {
        throw new TypeError('DRADIS: refusing to create a script URL for ' + url.href);
      }
      return url.href;
    },
  });
}

// Service workers exist only in secure contexts (HTTPS or localhost) and not in every
// private mode; without one, DRADIS simply works online only.
if ('serviceWorker' in navigator) {
  const policy = scriptURLPolicy();
  const url = policy ? policy.createScriptURL(workerURL.href) : workerURL.href;
  navigator.serviceWorker.register(url, { scope: scope.pathname }).catch((err) => {
    console.warn('DRADIS: service worker registration failed; offline use is unavailable.',
      err);
  });
}
