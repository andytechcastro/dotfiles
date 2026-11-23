package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"secrets-guard/internal/patterns"
	"secrets-guard/internal/store"
)

// fakeHash returns a deterministic 12-hex core, with a crafted collision pair
// so collision accounting can be tested without breaking HMAC.
func fakeHash(collisionPair [2]string) store.HashFunc {
	return func(_, v string) string {
		if v == collisionPair[0] || v == collisionPair[1] {
			return "aaaaaaaaaaaa"
		}
		sum := sha256.Sum256([]byte(v))
		return hex.EncodeToString(sum[:])[:12]
	}
}

type fakeAuditor struct {
	redacts []redactCall
	reveals []revealCall
}

type redactCall struct {
	session string
	names   []string
	changed int
}

type revealCall struct {
	session, tool string
	placeholders  []string
}

func (f *fakeAuditor) LogRedact(session string, names []string, changedTexts int) {
	f.redacts = append(f.redacts, redactCall{session, names, changedTexts})
}

func (f *fakeAuditor) LogReveal(session, tool string, placeholders []string) {
	f.reveals = append(f.reveals, revealCall{session, tool, placeholders})
}

// limitedBudget allows n registrations, then refuses.
type limitedBudget struct{ n int }

func (l *limitedBudget) Allow() bool {
	if l.n <= 0 {
		return false
	}
	l.n--
	return true
}

const (
	openaiTok    = "sk-proj-ABCDEFGHIJKLMNOPQRSTU"
	anthropicTok = "sk-ant-ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	bearerTok    = "dXNlcjpwYXNzd29yZDEyMzQ1Njc4OTAxMjM="
	awsTok       = "AKIAIOSFODNN7EXAMPLE"
)

func newTestEngine(t *testing.T) (*Engine, *store.Store, *fakeAuditor) {
	t.Helper()
	st := store.New([]byte("test-pepper-32-bytes-long-please!"))
	aud := &fakeAuditor{}
	e := New(st, nil, patterns.Detectors, aud)
	return e, st, aud
}

// mustRedact fails the test on unexpected error.
func mustRedact(t *testing.T, e *Engine, session string, texts []string, budget Budget) *RedactResult {
	t.Helper()
	res, err := e.Redact(session, texts, budget)
	if err != nil {
		t.Fatalf("Redact: %v", err)
	}
	return res
}

func TestRedactDeterministicPlaceholder(t *testing.T) {
	e, st, _ := newTestEngine(t)
	text := "use key " + openaiTok + " now"

	r1 := mustRedact(t, e, "s", []string{text}, nil)
	sizeAfter1 := st.Len()
	r2 := mustRedact(t, e, "s", []string{text}, nil)

	if r1.Texts[0] != r2.Texts[0] {
		t.Fatalf("redaction not deterministic:\n%q\n%q", r1.Texts[0], r2.Texts[0])
	}
	if got := st.Len(); got != sizeAfter1 {
		t.Fatalf("store grew on repeat redact: %d -> %d", sizeAfter1, got)
	}
	if len(r1.Findings) != 1 || r1.Findings[0].Name != "openai_key" || r1.Findings[0].Count != 1 {
		t.Fatalf("unexpected findings: %+v", r1.Findings)
	}
	if !strings.HasPrefix(r1.Findings[0].Placeholder, store.Prefix) ||
		!strings.HasSuffix(r1.Findings[0].Placeholder, store.Suffix) {
		t.Fatalf("bad placeholder shape: %q", r1.Findings[0].Placeholder)
	}
}

func TestRedactAggregatesAcrossTexts(t *testing.T) {
	e, _, _ := newTestEngine(t)
	res := mustRedact(t, e, "s", []string{
		"a " + openaiTok,
		"b " + openaiTok,
		"clean text",
	}, nil)
	if len(res.Findings) != 1 || res.Findings[0].Count != 2 {
		t.Fatalf("expected one aggregated finding count=2, got %+v", res.Findings)
	}
	if res.ChangedTexts != 2 {
		t.Fatalf("ChangedTexts = %d, want 2", res.ChangedTexts)
	}
}

func TestRevealRoundTrip(t *testing.T) {
	e, _, _ := newTestEngine(t)
	original := "token " + openaiTok + " and " + anthropicTok
	red := mustRedact(t, e, "s", []string{original}, nil).Texts[0]
	if red == original {
		t.Fatal("nothing was redacted")
	}
	rev := e.Reveal("s", "bash", red)
	if rev.Text != original {
		t.Fatalf("round trip failed:\n got %q\nwant %q", rev.Text, original)
	}
	if len(rev.Revealed) != 2 {
		t.Fatalf("Revealed = %v, want 2 placeholders", rev.Revealed)
	}
}

// SG-07: placeholders are session-scoped end to end. A token minted in one
// session must never rehydrate in another, and the same secret produces
// different tokens per session.
func TestPlaceholdersAreSessionScoped(t *testing.T) {
	e, _, _ := newTestEngine(t)
	red1 := mustRedact(t, e, "s1", []string{"aws " + awsTok}, nil).Texts[0]
	red2 := mustRedact(t, e, "s2", []string{"aws " + awsTok}, nil).Texts[0]
	if red1 == red2 {
		t.Fatal("same value minted identical placeholders in different sessions")
	}
	if rev := e.Reveal("s2", "bash", red1); rev.Text != red1 || len(rev.Revealed) != 0 {
		t.Fatalf("cross-session reveal succeeded: %q %+v", rev.Text, rev.Revealed)
	}
	if rev := e.Reveal("s1", "bash", red1); !strings.Contains(rev.Text, awsTok) {
		t.Fatalf("same-session reveal failed: %q", rev.Text)
	}
}

func TestRevealUnknownPlaceholderUntouched(t *testing.T) {
	e, _, _ := newTestEngine(t)
	text := "stale __SG_deadbeefcafe__ remains"
	rev := e.Reveal("s", "t", text)
	if rev.Text != text {
		t.Fatalf("unknown placeholder was altered: %q", rev.Text)
	}
	if len(rev.Revealed) != 0 {
		t.Fatalf("Revealed = %v, want empty", rev.Revealed)
	}
	if rev.Revealed == nil {
		t.Fatal("Revealed must be non-nil (JSON [] not null)")
	}
}

func TestGenericAssignmentKeepsNameAndSeparator(t *testing.T) {
	e, st, _ := newTestEngine(t)
	secret := "AbCdEfGhIjKlMnOp"
	res := mustRedact(t, e, "s", []string{"password=" + secret}, nil)
	ph := st.Placeholder("s", secret)
	want := "password=" + ph
	if res.Texts[0] != want {
		t.Fatalf("got %q, want %q", res.Texts[0], want)
	}
	if res.Findings[0].Name != "generic_assignment" {
		t.Fatalf("finding name = %q", res.Findings[0].Name)
	}
	if got := e.Reveal("s", "t", res.Texts[0]).Text; got != "password="+secret {
		t.Fatalf("reveal = %q", got)
	}
}

// SG-05: cookie / credential / authorization / auth names must be caught by
// generic_assignment — no bare `session` (deliberate exclusion, see README).
func TestCookieAuthAssignmentDetected(t *testing.T) {
	e, _, _ := newTestEngine(t)
	cases := []string{
		"Cookie: tramitapp_session=AbCdEf1234567890xy_z",
		`"credentials": "hunter2x9hunter2x9"`,
		"Authorization: dXNlcjpwYXNzd29yZDEyMzQ1Njc4OTAxMjM=",
		"auth: abcdefghijklmnopqrst",
	}
	for _, in := range cases {
		res := mustRedact(t, e, "s", []string{in}, nil)
		if len(res.Findings) == 0 {
			t.Errorf("no finding for %q", in)
		}
		for _, f := range res.Findings {
			if f.Name != "generic_assignment" && f.Name != "bearer_token" {
				t.Errorf("unexpected finding %q for %q", f.Name, in)
			}
		}
	}
}

func TestBearerKeepsPrefix(t *testing.T) {
	e, st, _ := newTestEngine(t)
	res := mustRedact(t, e, "s", []string{"Authorization: Bearer " + bearerTok}, nil)
	ph := st.Placeholder("s", bearerTok)
	want := "Authorization: Bearer " + ph
	if res.Texts[0] != want {
		t.Fatalf("got %q, want %q", res.Texts[0], want)
	}
	if res.Findings[0].Name != "bearer_token" {
		t.Fatalf("finding name = %q", res.Findings[0].Name)
	}
}

func TestRegexSecretAlsoRegisteredForReveal(t *testing.T) {
	e, _, _ := newTestEngine(t)
	res := mustRedact(t, e, "s", []string{"aws " + awsTok}, nil)
	if !strings.Contains(res.Texts[0], store.Prefix) {
		t.Fatal("no placeholder minted")
	}
	if got := e.Reveal("s", "t", res.Texts[0]).Text; got != "aws "+awsTok {
		t.Fatalf("reveal = %q", got)
	}
}

func TestLiteralPassLongestFirst(t *testing.T) {
	long := "0123456789abcdefghij" // 20 chars, contains short
	short := "0123456789abcdef"    // 16 chars, substring of long
	st := store.New([]byte("pepper"))
	e := New(st, []Seed{
		{Name: "env:SHORT", Value: short},
		{Name: "env:LONG", Value: long},
	}, nil, nil)

	res := mustRedact(t, e, "s", []string{"wrap " + long + " tail " + short}, nil)
	// Whole long must be claimed by LONG only; SHORT must not eat its prefix.
	if strings.Contains(res.Texts[0], short) || strings.Contains(res.Texts[0], long) {
		t.Fatalf("literals survived: %q", res.Texts[0])
	}
	byName := map[string]Finding{}
	for _, f := range res.Findings {
		byName[f.Name] = f
	}
	if f, ok := byName["env:LONG"]; !ok || f.Count != 1 {
		t.Fatalf("LONG finding = %+v", f)
	}
	if f, ok := byName["env:SHORT"]; !ok || f.Count != 1 {
		t.Fatalf("SHORT finding = %+v", f)
	}
	// LONG placeholder differs from SHORT placeholder.
	if byName["env:LONG"].Placeholder == byName["env:SHORT"].Placeholder {
		t.Fatal("distinct values produced equal placeholders")
	}
}

// Seeds must be minted per session, not at startup: the store is empty until
// a session's text actually contains the seed value.
func TestSeedsRegisterLazilyPerSession(t *testing.T) {
	st := store.New([]byte("pepper"))
	e := New(st, []Seed{{Name: "env:MY_TOKEN", Value: "seeded-secret-value-0123456789"}}, nil, nil)
	if st.Len() != 0 {
		t.Fatalf("store pre-populated at startup: %d", st.Len())
	}
	red1 := mustRedact(t, e, "a", []string{"x seeded-secret-value-0123456789 y"}, nil).Texts[0]
	red2 := mustRedact(t, e, "b", []string{"x seeded-secret-value-0123456789 y"}, nil).Texts[0]
	if red1 == red2 {
		t.Fatal("seed placeholder not session-scoped")
	}
	if !strings.Contains(e.Reveal("a", "bash", red1).Text, "seeded-secret-value") {
		t.Fatal("seed reveal failed")
	}
	if e.Reveal("b", "bash", red1).Text != red1 {
		t.Fatal("seed crossed sessions")
	}
}

func TestPlaceholderNotRewrappedByLaterPatterns(t *testing.T) {
	// generic_assignment's value class would happily match `__SG_…__`
	// (underscores are printable ASCII) if the guard were missing.
	e, st, _ := newTestEngine(t)
	res := mustRedact(t, e, "s", []string{"password: " + openaiTok}, nil)
	ph := st.Placeholder("s", openaiTok)
	if res.Texts[0] != "password: "+ph {
		t.Fatalf("got %q, want %q", res.Texts[0], "password: "+ph)
	}
	for _, f := range res.Findings {
		if f.Name == "generic_assignment" {
			t.Fatalf("generic_assignment re-wrapped a placeholder: %+v", f)
		}
	}
	if st.Len() != 1 {
		t.Fatalf("store size = %d, want 1 (placeholder must not register)", st.Len())
	}
}

// D-1 (SEV-2): quoted-placeholder re-wrap. `token="sk-ant-…"` lets the
// named pattern mint PH for the bare key; generic_assignment's quoted-value
// branch then captures "PH" WITH quotes. The dequoted anti-recursion check
// must prevent the ghost store entry and make ONE reveal pass (the shim does
// exactly one) restore the original byte-for-byte, quotes included.
func TestQuotedPlaceholderNotRewrapped(t *testing.T) {
	e, st, _ := newTestEngine(t)
	original := `token="` + anthropicTok + `"`
	res := mustRedact(t, e, "s", []string{original}, nil)
	if st.Len() != 1 {
		t.Fatalf("store = %d, want 1 (quoted placeholder must not register)", st.Len())
	}
	ph := st.Placeholder("s", anthropicTok)
	if want := `token="` + ph + `"`; res.Texts[0] != want {
		t.Fatalf("got %q, want %q", res.Texts[0], want)
	}
	for _, f := range res.Findings {
		if f.Name == "generic_assignment" {
			t.Fatalf("generic_assignment re-wrapped a quoted placeholder: %+v", f)
		}
	}
	if rev := e.Reveal("s", "bash", res.Texts[0]); rev.Text != original {
		t.Fatalf("one-pass reveal = %q, want exact original %q", rev.Text, original)
	}
}

// D-1 negative control: a quote pair around a REAL value must not be skipped
// by the dequoted check — quote-wrapped values register whole (span includes
// the quotes, pre-existing behavior) and one reveal pass restores the input
// byte-for-byte.
func TestQuotedRealValueStillRedacted(t *testing.T) {
	e, st, _ := newTestEngine(t)
	const input = `password="AbCdEfGhIjKlMnOp"`
	res := mustRedact(t, e, "s", []string{input}, nil)
	ph := st.Placeholder("s", `"AbCdEfGhIjKlMnOp"`)
	if res.Texts[0] != `password=`+ph {
		t.Fatalf("quoted real value not redacted: %q want %q", res.Texts[0], `password=`+ph)
	}
	if rev := e.Reveal("s", "bash", res.Texts[0]); rev.Text != input {
		t.Fatalf("reveal = %q, want %q", rev.Text, input)
	}
}

// D-3 (SEV-1) at engine level: the inline generic path must fire on prefixed
// names RE2's \b could not reach, and stay silent on benign names.
func TestGenericAssignmentIdentifierPrefix(t *testing.T) {
	e, _, _ := newTestEngine(t)
	const canary = "CanaryValue20chars_01"
	hits := []string{
		`DB_PASSWORD=` + canary,
		`GITHUB_TOKEN=` + canary,
		`MY_SECRET=` + canary,
		`AUTH_KEY=` + canary,
		`OPENAI_API_KEY=` + canary,
		`SESSION_TOKEN=` + canary,
		`access_token=` + canary,
		`X_PASSWORD=` + canary,
	}
	for _, in := range hits {
		res := mustRedact(t, e, "s", []string{in}, nil)
		if len(res.Findings) == 0 {
			t.Errorf("no finding for %q", in)
		}
		if strings.Contains(res.Texts[0], canary) {
			t.Errorf("value survived %q -> %q", in, res.Texts[0])
		}
	}
	for _, in := range []string{
		`PATH=/usr/local/bin/item0001`,
		`HOME=/Users/dev/projects/root`,
		`username=somelongvalue12345x`,
	} {
		res := mustRedact(t, e, "s", []string{in}, nil)
		if len(res.Findings) != 0 || res.Texts[0] != in {
			t.Errorf("benign %q touched: findings=%+v out=%q", in, res.Findings, res.Texts[0])
		}
	}
}

func TestCollisionFinding(t *testing.T) {
	pair := [2]string{strings.Repeat("A", 20), strings.Repeat("B", 20)}
	st := store.NewWithHash(fakeHash(pair))
	e := New(st, nil, patterns.Detectors, nil)

	res := mustRedact(t, e, "s", []string{
		"token: " + pair[0],
		"token: " + pair[1],
	}, nil)
	var collision *Finding
	for i, f := range res.Findings {
		if f.Name == "collision" {
			collision = &res.Findings[i]
		}
	}
	if collision == nil || collision.Count != 1 {
		t.Fatalf("collision finding missing: %+v", res.Findings)
	}
	// First value wins: reveal yields pair[0].
	rev := e.Reveal("s", "t", res.Texts[0])
	if !strings.Contains(rev.Text, pair[0]) {
		t.Fatalf("first value not kept: %q", rev.Text)
	}
}

// SG-02 rate limiting: once the budget refuses, Redact aborts with
// ErrRateLimited and no partial result leaks back.
func TestRedactBudgetExhaustion(t *testing.T) {
	e, st, _ := newTestEngine(t)
	texts := []string{
		"a " + openaiTok,
		"b " + anthropicTok,
		"c " + awsTok,
	}
	b := &limitedBudget{n: 2}
	res, err := e.Redact("s", texts, b)
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("err = %v, want ErrRateLimited", err)
	}
	if res != nil {
		t.Fatal("result must be nil on budget exhaustion")
	}
	if st.Len() != 2 {
		t.Fatalf("store = %d, want 2 (only allowed registrations)", st.Len())
	}
	// Duplicate values never charge the budget.
	b2 := &limitedBudget{n: 0}
	res2 := mustRedact(t, e, "s", []string{
		"a " + openaiTok, // already registered
		"b " + anthropicTok,
	}, b2)
	if strings.Contains(res2.Texts[0], openaiTok) {
		t.Fatal("known secret stopped being redacted")
	}
}

func TestAuditCalls(t *testing.T) {
	e, _, aud := newTestEngine(t)
	mustRedact(t, e, "sess-r", []string{"x " + openaiTok, "clean"}, nil)
	e.Reveal("sess-v", "bash", "nothing here")

	if len(aud.redacts) != 1 {
		t.Fatalf("redact audit calls = %d", len(aud.redacts))
	}
	r := aud.redacts[0]
	if r.session != "sess-r" || r.changed != 1 {
		t.Fatalf("redact audit = %+v", r)
	}
	if len(r.names) != 1 || r.names[0] != "openai_key" {
		t.Fatalf("audit names = %v", r.names)
	}
	if len(aud.reveals) != 1 || aud.reveals[0].tool != "bash" || len(aud.reveals[0].placeholders) != 0 {
		t.Fatalf("reveal audit = %+v", aud.reveals)
	}
}

func TestEmptyAndNilInput(t *testing.T) {
	e, _, _ := newTestEngine(t)
	res := mustRedact(t, e, "s", nil, nil)
	if res.Texts == nil || len(res.Texts) != 0 || res.Findings == nil {
		t.Fatalf("nil-ish output: %+v", res)
	}
}
