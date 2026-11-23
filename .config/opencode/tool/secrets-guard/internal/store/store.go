// Package store maps session-scoped placeholders to their secret values.
//
// Tokens are derived as the first 6 bytes of
// HMAC-SHA256(pepper, session || 0x1f || value), hex-encoded and rendered as
// __SG_<12 lowercase hex digits>__. The session salt is deliberate:
//
//   - a token is only resolvable inside the session that minted it, so
//     placeholder theft across sessions yields nothing (SG-07);
//   - an attacker who can drive the HMAC as an oracle in their own session
//     still cannot map guesses onto other sessions' real tokens (SG-02).
//
// The map lives in memory only: a daemon restart drops all values and
// placeholders stop rehydrating — by design.
package store

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"sync"
)

const (
	// Prefix and Suffix delimit placeholder tokens in text.
	Prefix  = "__SG_"
	Suffix  = "__"
	hashLen = 6 // bytes of HMAC digest used → 12 hex chars

	// sessionSep separates the session from the value inside the HMAC input.
	// 0x1f (unit separator) cannot appear in a session id or most secrets,
	// so (sessionA,valueB) never collides with (sessionB,valueA).
	sessionSep = 0x1f
)

// placeholderRE matches a complete placeholder token anywhere in text.
var placeholderRE = regexp.MustCompile(Prefix + `[0-9a-f]{12}` + Suffix)

// exactPlaceholderRE matches only whole strings that are a single placeholder.
var exactPlaceholderRE = regexp.MustCompile(`\A` + Prefix + `[0-9a-f]{12}` + Suffix + `\z`)

// HashFunc derives the 12-hex-char core for a (session, value) pair.
// Injected so tests can force placeholder collisions deterministically.
type HashFunc func(session, value string) string

// Store is a collision-safe, concurrency-safe registry of placeholder→value
// maps, one map per session.
type Store struct {
	mu       sync.RWMutex
	sessions map[string]map[string]string // session → placeholder → value
	hash     HashFunc
}

// New returns a Store keyed by HMAC-SHA256(pepper, session||0x1f||value).
func New(pepper []byte) *Store {
	key := append([]byte(nil), pepper...)
	return &Store{
		sessions: make(map[string]map[string]string),
		hash: func(session, v string) string {
			mac := hmac.New(sha256.New, key)
			mac.Write([]byte(session))
			mac.Write([]byte{sessionSep})
			mac.Write([]byte(v))
			return hex.EncodeToString(mac.Sum(nil)[:hashLen])
		},
	}
}

// NewWithHash returns a Store using a custom hash function (tests only).
func NewWithHash(h HashFunc) *Store {
	return &Store{sessions: make(map[string]map[string]string), hash: h}
}

// Placeholder returns the token that stands in for value within session.
func (s *Store) Placeholder(session, value string) string {
	return Prefix + s.hash(session, value) + Suffix
}

// Register stores value under its session-scoped placeholder. Within one
// session, first value wins: if a different value already occupies the token,
// Register returns the token with collision=true and does not overwrite.
func (s *Store) Register(session, value string) (placeholder string, collision bool) {
	ph := s.Placeholder(session, value)
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.sessions[session]
	if m == nil {
		m = make(map[string]string)
		s.sessions[session] = m
	}
	if existing, ok := m[ph]; ok {
		return ph, existing != value
	}
	m[ph] = value
	return ph, false
}

// IsNew reports whether registering value in session would create a new
// entry (rather than hit an existing one). Collisions count as not-new: they
// do not grow the store. Used by the server's registration rate budget.
func (s *Store) IsNew(session, value string) bool {
	ph := s.Placeholder(session, value)
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.sessions[session][ph]
	return !ok
}

// Lookup returns the value registered for a placeholder within session.
// Tokens minted by another session never resolve here.
func (s *Store) Lookup(session, placeholder string) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.sessions[session][placeholder]
	return v, ok
}

// Len reports how many placeholders are registered across all sessions.
func (s *Store) Len() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	n := 0
	for _, m := range s.sessions {
		n += len(m)
	}
	return n
}

// IsPlaceholderShape reports whether s is exactly one placeholder token.
// Used to skip already-redacted spans in later detection passes.
func IsPlaceholderShape(s string) bool {
	return exactPlaceholderRE.MatchString(s)
}

// HasKnown reports whether text carries at least one placeholder registered
// for session. The reveal limiter uses it to charge its bucket only on HITS:
// a miss returns the text verbatim and gains an attacker nothing, while the
// only oracle-valuable response (a successful rehydration) stays capped.
func (s *Store) HasKnown(session, text string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	m := s.sessions[session]
	if len(m) == 0 || !strings.Contains(text, Prefix) {
		return false
	}
	for _, tok := range placeholderRE.FindAllString(text, -1) {
		if _, ok := m[tok]; ok {
			return true
		}
	}
	return false
}

// ReplaceKnown rehydrates every placeholder in text that is registered for
// the given session. Unknown or foreign-session __SG_...__ tokens are left
// untouched. The returned slice lists distinct replaced placeholders in
// first-seen order (never nil).
func (s *Store) ReplaceKnown(session, text string) (string, []string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	m := s.sessions[session]
	var revealed []string
	seen := make(map[string]bool)
	out := placeholderRE.ReplaceAllStringFunc(text, func(tok string) string {
		v, ok := m[tok]
		if !ok {
			return tok
		}
		if !seen[tok] {
			seen[tok] = true
			revealed = append(revealed, tok)
		}
		return v
	})
	if revealed == nil {
		revealed = []string{}
	}
	return out, revealed
}

// FindAll returns the placeholder tokens present in text (with duplicates).
// Exported for the engine's reveal accounting and tests.
func FindAll(text string) []string {
	return placeholderRE.FindAllString(text, -1)
}
