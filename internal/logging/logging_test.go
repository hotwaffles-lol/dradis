package logging

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const canary = "canary-7f3a9"

func decodeLines(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var entries []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if line == "" {
			continue
		}
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("log line is not JSON: %q: %v", line, err)
		}
		entries = append(entries, entry)
	}
	return entries
}

func TestNewWritesJSON(t *testing.T) {
	var buf bytes.Buffer
	New(&buf).Info("hello", "n", 1)
	entries := decodeLines(t, &buf)
	if len(entries) != 1 || entries[0]["msg"] != "hello" {
		t.Fatalf("entries = %v, want one JSON entry with msg hello", entries)
	}
}

// Log times are UTC like every other instant in DRADIS, whatever the server's timezone.
func TestNewLogsUTC(t *testing.T) {
	saved := time.Local
	time.Local = time.FixedZone("UTC+1", 3600)
	t.Cleanup(func() { time.Local = saved })

	var buf bytes.Buffer
	New(&buf).Info("hello")
	stamp, ok := decodeLines(t, &buf)[0]["time"].(string)
	if !ok || !strings.HasSuffix(stamp, "Z") {
		t.Errorf("time = %v, want an RFC 3339 UTC timestamp ending in Z", stamp)
	}
}

func TestSecretIsRedactedEverywhere(t *testing.T) {
	secret := NewSecret(canary)

	var buf bytes.Buffer
	New(&buf).Info("event", "token", secret, "group", slog.GroupValue(slog.Any("s", secret)))
	if strings.Contains(buf.String(), canary) {
		t.Errorf("slog output leaked the secret: %s", buf.String())
	}

	for _, format := range []string{"%s", "%v", "%+v", "%#v", "%q"} {
		if out := fmt.Sprintf(format, secret); strings.Contains(out, canary) {
			t.Errorf("fmt %s leaked the secret: %s", format, out)
		}
	}
	if out, err := json.Marshal(secret); err != nil || strings.Contains(string(out), canary) {
		t.Errorf("json.Marshal = %s, %v; want redacted", out, err)
	}

	if secret.Reveal() != canary {
		t.Errorf("Reveal = %q, want the original value", secret.Reveal())
	}
}

func TestUserURLIsRedactedInLogs(t *testing.T) {
	url := UserURL("https://example.com/" + canary)
	var buf bytes.Buffer
	New(&buf).Info("saved", "url", url)
	if strings.Contains(buf.String(), canary) {
		t.Errorf("slog output leaked the URL: %s", buf.String())
	}
	if !strings.Contains(buf.String(), redacted) {
		t.Errorf("slog output = %s, want %s", buf.String(), redacted)
	}
}

func TestRequestsLogsPatternNotPath(t *testing.T) {
	var buf bytes.Buffer
	mux := http.NewServeMux()
	mux.HandleFunc("GET /items/{id}", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	})
	handler := Requests(New(&buf), mux)

	req := httptest.NewRequestWithContext(t.Context(), "GET", "/items/"+canary+"?q="+canary, nil)
	req.Header.Set("Cookie", "session="+canary)
	req.Header.Set("Authorization", "Bearer "+canary)
	req.Header.Set("User-Agent", canary)
	handler.ServeHTTP(httptest.NewRecorder(), req)

	if strings.Contains(buf.String(), canary) {
		t.Fatalf("request log leaked request data: %s", buf.String())
	}
	entries := decodeLines(t, &buf)
	if len(entries) != 1 {
		t.Fatalf("got %d log entries, want 1: %s", len(entries), buf.String())
	}
	entry := entries[0]
	if entry["route"] != "GET /items/{id}" {
		t.Errorf("route = %v, want the pattern GET /items/{id}", entry["route"])
	}
	if entry["method"] != "GET" {
		t.Errorf("method = %v, want GET", entry["method"])
	}
	if entry["status"] != float64(http.StatusTeapot) {
		t.Errorf("status = %v, want %d", entry["status"], http.StatusTeapot)
	}
	if _, ok := entry["duration_ms"].(float64); !ok {
		t.Errorf("duration_ms = %v, want a number", entry["duration_ms"])
	}
}

func TestRequestsUnmatchedRoute(t *testing.T) {
	var buf bytes.Buffer
	handler := Requests(New(&buf), http.NewServeMux())
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(),
		"GET", "/"+canary, nil))

	if strings.Contains(buf.String(), canary) {
		t.Fatalf("request log leaked the path: %s", buf.String())
	}
	entries := decodeLines(t, &buf)
	if entries[0]["route"] != unmatchedRoute || entries[0]["status"] != float64(404) {
		t.Errorf("entry = %v, want route %q and status 404", entries[0], unmatchedRoute)
	}
}

// Methods are client-controlled; a custom one could carry anything.
func TestRequestsNonstandardMethod(t *testing.T) {
	var buf bytes.Buffer
	handler := Requests(New(&buf), http.NewServeMux())
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(),
		canary, "/", nil))

	if strings.Contains(buf.String(), canary) {
		t.Fatalf("request log leaked the method: %s", buf.String())
	}
	if got := decodeLines(t, &buf)[0]["method"]; got != otherMethod {
		t.Errorf("method = %v, want %q", got, otherMethod)
	}
}

func TestRequestsDefaultStatusIs200(t *testing.T) {
	var buf bytes.Buffer
	handler := Requests(New(&buf), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := w.Write([]byte("ok")); err != nil {
			t.Errorf("write: %v", err)
		}
	}))
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(),
		"GET", "/", nil))
	if got := decodeLines(t, &buf)[0]["status"]; got != float64(200) {
		t.Errorf("status = %v, want 200", got)
	}
}

func TestRequestsServerErrorLogsAtErrorLevel(t *testing.T) {
	var buf bytes.Buffer
	handler := Requests(New(&buf), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(),
		"GET", "/", nil))
	if got := decodeLines(t, &buf)[0]["level"]; got != "ERROR" {
		t.Errorf("level = %v, want ERROR", got)
	}
}

// fmt formats a struct's unexported fields by reflection, without calling their methods, so a
// Secret inside a struct must still not expose its value.
func TestSecretInsideStructIsNotPrinted(t *testing.T) {
	type session struct {
		id    Secret
		owner string
	}
	s := session{id: NewSecret(canary), owner: "usr_x"}
	for _, format := range []string{"%v", "%+v", "%#v"} {
		if out := fmt.Sprintf(format, s); strings.Contains(out, canary) {
			t.Errorf("fmt %s of a struct leaked the secret: %s", format, out)
		}
	}
}
