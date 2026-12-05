package policy

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// allowlist holds approved exceptions: file path from the repo root (slash-separated) ->
// reason. Keep exempt code in small files of its own. Empty means none have been needed.
var allowlist = map[string]string{}

// trustedTypes are html/template's types that mark a string as already safe, skipping
// escaping. Converting data to one of them renders it raw.
var trustedTypes = map[string]bool{
	"HTML": true, "HTMLAttr": true, "JS": true, "JSStr": true, "CSS": true, "URL": true,
	"Srcset": true,
}

const (
	htmlTemplatePath = "html/template"
	textTemplatePath = "text/template"
)

// jsHTMLSinks parse a string as HTML, or let code mint Trusted Types values that would.
// Matches property access, bracket access and calls. Trusted Types blocks most of these in
// browsers that enforce it; this check covers every browser.
//   - HTML parsers: innerHTML, outerHTML, insertAdjacentHTML, document.write(ln),
//     setHTMLUnsafe, parseHTMLUnsafe, createContextualFragment, DOMParser/parseFromString,
//     and iframe srcdoc.
//   - Policies: createHTML and createScript (a policy that makes HTML or script from strings
//     undoes Trusted Types), and a policy named "default", which the browser applies to
//     every plain string. createScriptURL is allowed: app.js needs it for the worker.
var jsHTMLSinks = regexp.MustCompile(`\b(innerHTML|outerHTML|insertAdjacentHTML|` +
	`setHTMLUnsafe|parseHTMLUnsafe|createContextualFragment|DOMParser|parseFromString|` +
	`srcdoc|createHTML|createScript)\b|\bdocument\s*\.\s*write(ln)?\b|` +
	"createPolicy\\s*\\(\\s*['\"`]default['\"`]")

// cssURLs matches url(...) and @import, which make the browser load another file.
var cssURLs = regexp.MustCompile(`(?i)\burl\(|@import\b`)

type violation struct {
	file string
	line int
	what string
}

func (v violation) String() string { return fmt.Sprintf("%s:%d: %s", v.file, v.line, v.what) }

// checkGo reports banned imports and uses of html/template's trusted types in one Go file.
func checkGo(name string, src []byte) ([]violation, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, name, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	var found []violation
	report := func(pos token.Pos, what string) {
		found = append(found, violation{name, fset.Position(pos).Line, what})
	}

	htmlTemplateName := ""
	for _, imp := range file.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			return nil, err
		}
		switch path {
		case textTemplatePath:
			report(imp.Pos(), "imports text/template, which doesn't escape; use html/template")
		case htmlTemplatePath:
			htmlTemplateName = "template"
			if imp.Name != nil {
				htmlTemplateName = imp.Name.Name
			}
			if htmlTemplateName == "." {
				// Trusted types would be bare identifiers, untraceable without type checking.
				report(imp.Pos(), "dot-imports html/template; import it by name")
			}
		}
	}
	if htmlTemplateName == "" || htmlTemplateName == "." || htmlTemplateName == "_" {
		return found, nil
	}
	ast.Inspect(file, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		pkg, ok := sel.X.(*ast.Ident)
		if ok && pkg.Name == htmlTemplateName && trustedTypes[sel.Sel.Name] {
			report(sel.Pos(), fmt.Sprintf(
				"uses html/template.%s, which renders its value unescaped", sel.Sel.Name))
		}
		return true
	})
	return found, nil
}

// checkJS reports DOM APIs that parse strings as HTML.
func checkJS(name string, src []byte) []violation {
	var found []violation
	for _, loc := range jsHTMLSinks.FindAllIndex(src, -1) {
		found = append(found, violation{name, lineAt(src, loc[0]), fmt.Sprintf(
			"uses %s, which parses HTML or script from a string; build the DOM with "+
				"createElement and textContent",
			src[loc[0]:loc[1]])})
	}
	return found
}

// checkCSS reports every url() and @import. The service worker caches a page's assets by
// their hashed names, and a CSS reference can only name the unhashed file, so it would break
// offline. Root-relative or external targets would also break sub-paths or hard rule 1.
// Lift this when a chunk needs one and makes the worker cache it.
func checkCSS(name string, src []byte) []violation {
	var found []violation
	for _, loc := range cssURLs.FindAllIndex(src, -1) {
		found = append(found, violation{name, lineAt(src, loc[0]), fmt.Sprintf(
			"%s loads another file, which the service worker doesn't cache offline",
			src[loc[0]:loc[1]])})
	}
	return found
}

func lineAt(src []byte, offset int) int {
	return 1 + strings.Count(string(src[:offset]), "\n")
}

// repoRoot walks up from the test's directory to the one holding go.mod.
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above the test directory")
		}
		dir = parent
	}
}

// skippedDirs hold no DRADIS source: VCS data, the local database, dependencies.
var skippedDirs = map[string]bool{".git": true, "data": true, "node_modules": true}

func TestRepositoryFollowsPolicy(t *testing.T) {
	root := repoRoot(t)
	var found []violation
	counts := map[string]int{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != root && skippedDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		ext := filepath.Ext(path)
		if ext != ".go" && ext != ".js" && ext != ".mjs" && ext != ".css" {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		counts[ext]++
		switch ext {
		case ".go":
			v, err := checkGo(rel, src)
			if err != nil {
				return err
			}
			found = append(found, v...)
		case ".js", ".mjs":
			found = append(found, checkJS(rel, src)...)
		case ".css":
			found = append(found, checkCSS(rel, src)...)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	// Guards against the walk silently scanning nothing (wrong root, renamed dirs).
	if counts[".go"] == 0 || counts[".css"] == 0 || counts[".js"] == 0 {
		t.Fatalf("scanned %v; expected Go, CSS and JavaScript files", counts)
	}
	for _, v := range found {
		if _, ok := allowlist[v.file]; ok {
			continue
		}
		t.Error(v)
	}
}

func TestCheckGo(t *testing.T) {
	tests := []struct {
		name, src string
		want      []int // lines with violations
	}{
		{"clean", `package p
import "html/template"
var t = template.Must(template.New("x").Parse("{{.}}"))`, nil},
		{"trusted HTML", `package p
import "html/template"
var x = template.HTML("<b>")`, []int{3}},
		{"aliased", `package p
import ht "html/template"
var x = ht.HTML("<b>")`, []int{3}},
		{"every trusted type", `package p
import "html/template"
var (
	a = template.HTMLAttr("")
	b = template.JS("")
	c = template.JSStr("")
	d = template.CSS("")
	e = template.URL("")
	f = template.Srcset("")
)`, []int{4, 5, 6, 7, 8, 9}},
		{"type use, not conversion", `package p
import "html/template"
func f(x template.HTML) {}`, []int{3}},
		{"text/template", `package p
import "text/template"
var _ = template.New`, []int{2}},
		{"aliased text/template", `package p
import tt "text/template"
var _ = tt.New`, []int{2}},
		{"dot import", `package p
import . "html/template"
var x = HTML("<b>")`, []int{2}},
		// Another package's HTML (e.g. a local type) is fine.
		{"unrelated HTML", `package p
import "strings"
type page struct{ HTML string }
var _ = strings.ToUpper(page{}.HTML)`, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			found, err := checkGo("x.go", []byte(tt.src))
			if err != nil {
				t.Fatalf("checkGo: %v", err)
			}
			assertLines(t, found, tt.want)
		})
	}
}

func TestCheckJS(t *testing.T) {
	tests := []struct {
		name, src string
		want      []int
	}{
		{"clean", "el.textContent = x;\nconst p = document.createElement('p');", nil},
		{"innerHTML", "\nel.innerHTML = x;", []int{2}},
		{"bracket access", `el["outerHTML"] = x;`, []int{1}},
		{"insertAdjacentHTML", `el.insertAdjacentHTML("beforeend", x);`, []int{1}},
		{"document.write", "document.write(x);\ndocument . writeln(x);", []int{1, 2}},
		{"innerText is fine", "el.innerText = x;", nil},
		{"setHTMLUnsafe", "el.setHTMLUnsafe(x);", []int{1}},
		{"parseHTMLUnsafe", "Document.parseHTMLUnsafe(x);", []int{1}},
		{"createContextualFragment", "range.createContextualFragment(x);", []int{1}},
		{"DOMParser", "new DOMParser().parseFromString(x, 'text/html');", []int{1, 1}},
		{"srcdoc", "frame.srcdoc = x;", []int{1}},
		{"createHTML policy", "p = trustedTypes.createPolicy('a', { createHTML: (s) => s });",
			[]int{1}},
		{"createScript policy", "p = trustedTypes.createPolicy('a', {\n createScript(s) {} });",
			[]int{2}},
		{"default policy", "trustedTypes.createPolicy( \"default\", {});", []int{1}},
		{"default policy, template string", "trustedTypes.createPolicy(`default`, {});",
			[]int{1}},
		{"createScriptURL is fine", "trustedTypes.createPolicy('dradis', {\n" +
			" createScriptURL(s) { return s; } });", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertLines(t, checkJS("x.js", []byte(tt.src)), tt.want)
		})
	}
}

func TestCheckCSS(t *testing.T) {
	tests := []struct {
		name, src string
		want      []int
	}{
		{"relative", "a {\n  background: url(icons/x.svg);\n}", []int{2}},
		{"root-relative", `a { background: url(/static/x.svg); }`, []int{1}},
		{"quoted", `a { background: url('x.svg'); }`, []int{1}},
		{"external", `@font-face { src: url(https://fonts.example/f.woff2); }`, []int{1}},
		{"data URL", `a { background: url(data:image/png;base64,AAAA); }`, []int{1}},
		{"import", "a {}\n@import \"base.css\";", []int{2}},
		{"uppercase URL", `a { background: URL(x.png); }`, []int{1}},
		{"no references", `a { color: red; } .url-like { content: "url"; }`, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertLines(t, checkCSS("x.css", []byte(tt.src)), tt.want)
		})
	}
}

func assertLines(t *testing.T, found []violation, want []int) {
	t.Helper()
	var got []int
	for _, v := range found {
		got = append(got, v.line)
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("violations on lines %v, want %v: %v", got, want, found)
	}
}
