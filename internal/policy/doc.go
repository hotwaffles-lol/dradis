// Package policy holds tests that enforce DRADIS's hard rules across the whole repository
// (docs/design.md, "Hard rules"). It has no runtime code. The tests fail with file and line:
//
//   - Go: no html/template trusted types (template.HTML, JS, CSS, URL, ...), however the
//     package is imported or aliased, and no text/template, which doesn't escape at all.
//   - JavaScript: no innerHTML, outerHTML, insertAdjacentHTML or document.write.
//   - CSS: url() and @import must be relative paths. A path starting with "/" breaks sub-path
//     deployments; a scheme (https:, data:) or "//" loads from outside DRADIS or is blocked
//     by the CSP.
//
// A genuine exception goes in the allowlist in policy_test.go, with a reason, and needs the
// maintainer's approval.
package policy
