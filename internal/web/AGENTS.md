# internal/web

How the package works is in its doc comments (`go doc ./internal/web`). These are the rules
for changing it.

## Routes

- Add every route to `Server.routes()`, with the base path in its pattern
  (`"GET " + base + "/x"`). Don't wrap the mux in `http.StripPrefix`: it hands handlers a
  copy of the request, so the request log can't see the matched pattern.
- Links in templates go through `{{asset "/app.css"}}` for static files (content-hashed
  name) and `{{path "/x"}}` for everything else; never hard-code a leading `/`
  (`assets/embed_test.go` checks templates; `internal/policy` bans CSS `url()` and `@import`).
- `/static/` serves only files built into the binary, identical for every user: hashed names
  as `immutable` for a year, plain names revalidated (`static.go`). User content (favicons and
  preview images, chunks 5 and 6) must never be served from there.
- Test new routes under both base paths (`forEachBasePath` in `server_test.go`).
- The log canary test (`canary_test.go`) fails if a route in `routes()` is never requested.
  Add a request for each new route there, with the canary in whatever the route reads.

## Service worker

`assets/sw.js` caches the home page and its assets; `docs/design.md` "Page load" describes
it, and `assets/sw_test.mjs` tests it. It depends on the page headers set in
`pageCacheHeaders` (`server.go`): keep the header names in step with the constants at the top
of `sw.js`.

If a released worker or its cache goes bad, the recovery levers, mildest first:

1. Bump `CACHE_VERSION` in `sw.js`; `activate` deletes the old cache.
2. Send `Clear-Site-Data: "storage"`, which should remove the cache and the worker. It must be
   on a response the browser loads from the network: the home page is answered from the
   cache, so a header there is never seen. Not yet tried in DRADIS; Safari's support is
   checked in chunk 3.
3. Last resort: ship a `sw.js` that deletes its caches and calls
   `self.registration.unregister()`.

## Middleware

Order, outermost first: body cap → request log → panic recovery → security headers → Host
check → declared body size check → routes. The body cap must get net/http's own writer (see
`CapBody`). Recovery sits inside the request log so recovered panics are logged as 500s.
Security headers sit outside the Host check so rejections carry them. Changing the order
means updating `Server.middleware`'s doc comment and the tests that pin it.

## Logging

Never log anything from the request (path, query, headers, cookies, body, Host) or an error
that might quote it. Log a fixed message and IDs instead. The canary test catches most
mistakes, but only for data it sends; think about new inputs too.
