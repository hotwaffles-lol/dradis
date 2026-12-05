// Package policy holds tests that enforce DRADIS's hard rules across the whole repository
// (docs/design.md, "Hard rules"). It has no runtime code. The tests fail with file and line:
//
//   - Go: no html/template trusted types (template.HTML, JS, CSS, URL, ...), however the
//     package is imported or aliased, and no text/template, which doesn't escape at all.
//   - JavaScript: no innerHTML, outerHTML, insertAdjacentHTML or document.write.
//   - CSS: no url() or @import. The service worker caches assets by their content-hashed
//     names, which CSS can't know, so a referenced file would be missing offline; a
//     root-relative or external target would also break sub-paths or hard rule 1. Lift the
//     rule when a chunk needs a reference and makes the worker cache it.
//
// A genuine exception goes in the allowlist in policy_test.go, with a reason, and needs the
// maintainer's approval.
package policy
