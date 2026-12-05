package id

import (
	"errors"
	"regexp"
	"strings"
	"testing"
)

var testPrefix = MustPrefix("bm")

func TestNewFormat(t *testing.T) {
	got := New(testPrefix)
	if !regexp.MustCompile(`^bm_[a-z2-7]{26}$`).MatchString(got) {
		t.Fatalf("New = %q, want bm_ followed by 26 lowercase base32 characters", got)
	}
}

func TestNewIsUnique(t *testing.T) {
	const count = 10_000
	seen := make(map[string]bool, count)
	for range count {
		got := New(testPrefix)
		if seen[got] {
			t.Fatalf("duplicate ID %q", got)
		}
		seen[got] = true
	}
}

func TestParseAcceptsGenerated(t *testing.T) {
	want := New(testPrefix)
	got, err := Parse(testPrefix, want)
	if err != nil {
		t.Fatalf("Parse(%q): %v", want, err)
	}
	if got != want {
		t.Fatalf("Parse = %q, want %q", got, want)
	}
}

func TestParseRejects(t *testing.T) {
	valid := New(testPrefix)
	random := strings.TrimPrefix(valid, "bm_")
	tests := map[string]string{
		"empty":            "",
		"wrong prefix":     "usr_" + random,
		"prefix only":      "bm_",
		"no separator":     "bm" + random,
		"too short":        valid[:len(valid)-1],
		"too long":         valid + "a",
		"uppercase":        "bm_" + strings.ToUpper(random),
		"not base32 digit": "bm_" + random[:25] + "1",
		"not base32 char":  "bm_" + random[:25] + "-",
		"prefix as suffix": random + "_bm",
	}
	for name, input := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := Parse(testPrefix, input)
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Parse(%q) err = %v, want ErrInvalid", input, err)
			}
		})
	}
}

func TestMustPrefixPanicsOnInvalid(t *testing.T) {
	for _, bad := range []string{"", "b", "toolong", "BM", "b_m", "b1"} {
		t.Run(bad, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatalf("MustPrefix(%q) did not panic", bad)
				}
			}()
			MustPrefix(bad)
		})
	}
}

// FuzzParse checks Parse never panics on untrusted input, and accepts only well-formed IDs
// of its own kind.
func FuzzParse(f *testing.F) {
	p := MustPrefix("bm")
	for _, seed := range []string{
		New(p), New(MustPrefix("usr")), "bm_", "bm_" + strings.Repeat("a", randomLen+1),
		"BM_" + strings.Repeat("a", randomLen), "bm_" + strings.Repeat("1", randomLen), "",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, s string) {
		got, err := Parse(p, s)
		if err != nil {
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Parse(%q) error = %v, want ErrInvalid", s, err)
			}
			return
		}
		random, ok := strings.CutPrefix(got, "bm_")
		if got != s || !ok || len(random) != randomLen ||
			strings.Trim(random, "abcdefghijklmnopqrstuvwxyz234567") != "" {
			t.Fatalf("Parse accepted %q as %q", s, got)
		}
	})
}
