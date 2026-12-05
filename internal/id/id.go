// Package id generates and validates record IDs: a short type prefix, an underscore, and 26
// random lowercase base32 characters, e.g. "bm_k3j5…". IDs are unguessable (at least 128 bits
// from crypto/rand) so they can appear in URLs, and the prefix makes them readable in logs and
// lets code reject an ID of the wrong kind.
//
// Unguessable IDs are a second layer only. Access control is the owner check on every query.
//
// Each kind of record should wrap these in its own type (e.g. `type UserID string` with
// NewUserID and ParseUserID) where the record is defined, so IDs of different kinds can't be
// mixed up at compile time.
package id

import (
	"crypto/rand"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// randomLen is the length of crypto/rand.Text's output: 26 base32 characters, 130 bits.
const randomLen = 26

var (
	prefixPattern = regexp.MustCompile(`^[a-z]{2,4}$`)
	// Lowercased standard base32 alphabet, exactly randomLen characters.
	randomPattern = regexp.MustCompile(`^[a-z2-7]{` + strconv.Itoa(randomLen) + `}$`)
)

// ErrInvalid is returned by Parse for any malformed ID or wrong prefix.
var ErrInvalid = errors.New("invalid id")

// Prefix identifies a kind of record. Create one with MustPrefix at package level.
type Prefix struct {
	value string
}

// MustPrefix returns a Prefix of 2–4 lowercase letters. It panics on anything else, because
// prefixes are constants in code and a bad one is a programming error.
func MustPrefix(value string) Prefix {
	if !prefixPattern.MatchString(value) {
		panic(fmt.Sprintf("id: invalid prefix %q: want 2-4 lowercase letters", value))
	}
	return Prefix{value: value}
}

// New returns a new random ID with the given prefix.
func New(p Prefix) string {
	// rand.Text uses the uppercase standard base32 alphabet; lowercase reads better in URLs.
	// Since Go 1.24 crypto/rand never returns an error (it crashes the program instead), so
	// there is nothing to handle here.
	return p.value + "_" + strings.ToLower(rand.Text())
}

// Parse checks that s is a well-formed ID with prefix p and returns it unchanged.
// Any problem returns ErrInvalid, without echoing s, since IDs may come from untrusted input.
func Parse(p Prefix, s string) (string, error) {
	random, ok := strings.CutPrefix(s, p.value+"_")
	if !ok || !randomPattern.MatchString(random) {
		return "", ErrInvalid
	}
	return s, nil
}
