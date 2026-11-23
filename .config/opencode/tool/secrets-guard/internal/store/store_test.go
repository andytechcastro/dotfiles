package store

import (
	"strings"
	"testing"
)

func TestPlaceholderShapeAndDeterminism(t *testing.T) {
	s := New([]byte("pepper-value-32-bytes-aaaaaaaaaaaa"))
	p1 := s.Placeholder("sess-a", "hunter2hunter2hunter2")
	p2 := s.Placeholder("sess-a", "hunter2hunter2hunter2")
	if p1 != p2 {
		t.Fatalf("not deterministic: %q vs %q", p1, p2)
	}
	if !IsPlaceholderShape(p1) {
		t.Fatalf("own placeholder rejected: %q", p1)
	}
	if len(p1) != len(Prefix)+12+len(Suffix) {
		t.Fatalf("unexpected length: %q", p1)
	}
	if !strings.HasPrefix(p1, "__SG_") || !strings.HasSuffix(p1, "__") {
		t.Fatalf("bad shape: %q", p1)
	}
	// Different pepper → different token (pepper actually keyed).
	other := New([]byte("pepper-value-32-bytes-bbbbbbbbbbbb"))
	if other.Placeholder("sess-a", "hunter2hunter2hunter2") == p1 {
		t.Fatal("pepper ignored")
	}
}

// SG-02/SG-07: the session is mixed into the token derivation, so the same
// value yields different tokens per session and one session's token is
// meaningless to another.
func TestPlaceholderIsSessionSalted(t *testing.T) {
	s := New([]byte("pepper"))
	v := "same-value-both-places-0123"
	a := s.Placeholder("session-a", v)
	b := s.Placeholder("session-b", v)
	if a == b {
		t.Fatal("same value produced identical placeholders across sessions")
	}
	// Order-sensitive derivation: ("ab"⊕"c") must differ from ("a"⊕"bc"),
	// otherwise the 0x1f separator is decorative.
	if s.Placeholder("ab", "c") == s.Placeholder("a", "bc") {
		t.Fatal("session/value boundary collision")
	}
}

func TestRegisterCollisionKeepsFirstPerSession(t *testing.T) {
	fake := NewWithHash(func(string, string) string { return "000000000000" })
	v1, v2 := "value-one", "value-two"
	ph1, col1 := fake.Register("s", v1)
	ph2, col2 := fake.Register("s", v2)
	if col1 {
		t.Fatal("first registration flagged as collision")
	}
	if !col2 {
		t.Fatal("second registration not flagged")
	}
	if ph1 != ph2 {
		t.Fatal("hash collision should share token")
	}
	if got, _ := fake.Lookup("s", ph1); got != v1 {
		t.Fatalf("first value not kept: %q", got)
	}
	// Re-registering same value is idempotent, no collision, no growth.
	if _, col := fake.Register("s", v1); col {
		t.Fatal("same value flagged as collision")
	}
	if fake.Len() != 1 {
		t.Fatalf("Len = %d, want 1", fake.Len())
	}
	// Other sessions are isolated namespaces: same token, own value.
	if ph, col := fake.Register("other", v2); ph != ph1 || col {
		t.Fatalf("other-session register: ph=%q col=%v", ph, col)
	}
	if got, _ := fake.Lookup("other", ph1); got != v2 {
		t.Fatalf("other-session value = %q, want %q", got, v2)
	}
	if fake.Len() != 2 {
		t.Fatalf("Len = %d, want 2", fake.Len())
	}
}

func TestLookupAndReplaceKnownRespectSessionScope(t *testing.T) {
	s := New([]byte("pepper"))
	ph, _ := s.Register("owner", "topsecretvalue123")
	if _, ok := s.Lookup("stranger", ph); ok {
		t.Fatal("cross-session Lookup resolved a foreign token")
	}
	if _, ok := s.Lookup("owner", ph); !ok {
		t.Fatal("own-session Lookup failed")
	}
	out, revealed := s.ReplaceKnown("stranger", "x="+ph)
	if out != "x="+ph || len(revealed) != 0 {
		t.Fatalf("cross-session ReplaceKnown rehydrated: %q %v", out, revealed)
	}
}

func TestReplaceKnown(t *testing.T) {
	fake := NewWithHash(func(session, v string) string {
		if v == "secretA" {
			return "111111111111"
		}
		return "222222222222"
	})
	fake.Register("s", "secretA")

	text := "a=__SG_111111111111__ b=__SG_111111111111__ u=__SG_deadbeefcafe__ n=__SG_abc__"
	out, revealed := fake.ReplaceKnown("s", text)
	want := "a=secretA b=secretA u=__SG_deadbeefcafe__ n=__SG_abc__"
	if out != want {
		t.Fatalf("got  %q\nwant %q", out, want)
	}
	if len(revealed) != 1 || revealed[0] != "__SG_111111111111__" {
		t.Fatalf("revealed = %v, want one distinct placeholder", revealed)
	}
}

func TestIsNew(t *testing.T) {
	s := New([]byte("pepper"))
	v := "brand-new-secret-value-000"
	if !s.IsNew("s", v) {
		t.Fatal("unknown value reported as existing")
	}
	s.Register("s", v)
	if s.IsNew("s", v) {
		t.Fatal("registered value reported as new")
	}
	if !s.IsNew("other-session", v) {
		t.Fatal("value must be new in a different session")
	}
}

func TestLenAcrossSessions(t *testing.T) {
	fake := NewWithHash(func(string, string) string { return "000000000000" })
	fake.Register("a", "v1")
	fake.Register("a", "v2") // collision, no growth
	fake.Register("b", "v3") // isolated namespace, grows
	if got := fake.Len(); got != 2 {
		t.Fatalf("Len = %d, want 2", got)
	}
}

func TestIsPlaceholderShapeRejectsNearMisses(t *testing.T) {
	for _, s := range []string{
		"__SG_3F8A1C9D2B4E__", // uppercase
		"__SG_3f8a1c9d2b4__",  // 11 hex
		"__SG_3f8a1c9d2b4e___",
		"x__SG_3f8a1c9d2b4e__",
		"prefix __SG_3f8a1c9d2b4e__ suffix",
	} {
		if IsPlaceholderShape(s) {
			t.Errorf("should not match shape: %q", s)
		}
	}
}
