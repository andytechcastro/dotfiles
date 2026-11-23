// Package engine is the secrets-guard core: two-pass redaction (literal
// seeds first, named regex second) and placeholder rehydration. It has no
// knowledge of HTTP or sockets — handlers are driven adapters around it.
//
// All placeholder minting and rehydration is session-scoped: seeds are
// registered lazily per session on first sighting, so a token minted in one
// session never resolves in another.
package engine

import (
	"errors"
	"sort"
	"strings"

	"secrets-guard/internal/patterns"
	"secrets-guard/internal/store"
)

// ErrRateLimited aborts a Redact mid-flight because the caller's registration
// budget ran out. Partial registrations stay (bounded by the budget); the
// request itself must be rejected with 429.
var ErrRateLimited = errors.New("registration budget exhausted")

// Budget gates new placeholder registrations during Redact. Allow is called
// once per value that would grow the store; returning false aborts the pass.
// A nil Budget means unlimited (in-process callers and tests).
type Budget interface {
	Allow() bool
}

// Seed is a known literal secret registered at startup.
type Seed struct {
	Name  string // pattern name reported in findings, e.g. "env:GITHUB_TOKEN"
	Value string
}

// Finding is one (pattern, placeholder) pair aggregated across all texts of
// a redact request.
type Finding struct {
	Name        string
	Placeholder string
	Count       int
}

// RedactResult carries the rewritten texts plus aggregated findings.
type RedactResult struct {
	Texts        []string
	Findings     []Finding
	ChangedTexts int
}

// RevealResult carries the rehydrated text and distinct placeholders that
// were replaced.
type RevealResult struct {
	Text     string
	Revealed []string
}

// Auditor is the outbound port for the JSONL audit trail. Best-effort:
// implementations must not fail the request path.
type Auditor interface {
	LogRedact(session string, names []string, changedTexts int)
	LogReveal(session, tool string, placeholders []string)
}

type seedEntry struct {
	name  string
	value string
}

// Engine orchestrates detection, placeholder minting and rehydration.
type Engine struct {
	store     *store.Store
	seeds     []seedEntry
	detectors []patterns.Detector
	auditor   Auditor
}

// New wires an Engine. Seed values are sorted longest-first so a literal
// containing another literal is claimed whole; they are registered into the
// store lazily per session (never at startup) so tokens stay session-scoped.
// detectors defaults to patterns.Detectors when nil; the parameter exists so
// tests can isolate passes. auditor may be nil.
func New(st *store.Store, seeds []Seed, detectors []patterns.Detector, auditor Auditor) *Engine {
	if detectors == nil {
		detectors = patterns.Detectors
	}
	e := &Engine{store: st, detectors: detectors, auditor: auditor}
	entries := make([]seedEntry, 0, len(seeds))
	for _, s := range seeds {
		if s.Value == "" {
			continue
		}
		entries = append(entries, seedEntry{name: s.Name, value: s.Value})
	}
	sort.Slice(entries, func(i, j int) bool {
		if len(entries[i].value) != len(entries[j].value) {
			return len(entries[i].value) > len(entries[j].value)
		}
		return entries[i].name < entries[j].name
	})
	e.seeds = entries
	return e
}

// Redact runs the two detection passes over each text and aggregates
// findings across the whole request. budget (may be nil) caps how many NEW
// placeholders the request may mint; when exhausted, Redact returns
// ErrRateLimited and no result.
func (e *Engine) Redact(session string, texts []string, budget Budget) (*RedactResult, error) {
	out := make([]string, len(texts))
	agg := &aggregator{index: make(map[string]int)}
	changed := 0
	for i, t := range texts {
		s, err := e.redactLiterals(session, t, agg, budget)
		if err != nil {
			return nil, err
		}
		s, err = e.redactPatterns(session, s, agg, budget)
		if err != nil {
			return nil, err
		}
		out[i] = s
		if s != t {
			changed++
		}
	}
	findings := agg.finish()
	if agg.collisions > 0 {
		findings = append(findings, Finding{Name: "collision", Placeholder: agg.firstCollisionPH, Count: agg.collisions})
	}
	if e.auditor != nil {
		e.auditor.LogRedact(session, uniqueNames(findings), changed)
	}
	return &RedactResult{Texts: out, Findings: findings, ChangedTexts: changed}, nil
}

// Reveal replaces every placeholder registered for session in text; unknown
// and foreign-session tokens stay untouched.
func (e *Engine) Reveal(session, tool, text string) *RevealResult {
	out, revealed := e.store.ReplaceKnown(session, text)
	if e.auditor != nil {
		e.auditor.LogReveal(session, tool, revealed)
	}
	return &RevealResult{Text: out, Revealed: revealed}
}

// charge consumes one budget unit if st would create a new entry for
// (session, value). Returns false when the budget refuses.
func charge(budget Budget, st *store.Store, session, value string) bool {
	if budget == nil || !st.IsNew(session, value) {
		return true
	}
	return budget.Allow()
}

func (e *Engine) redactLiterals(session, text string, agg *aggregator, budget Budget) (string, error) {
	for _, s := range e.seeds {
		n := strings.Count(text, s.value)
		if n == 0 {
			continue
		}
		if !charge(budget, e.store, session, s.value) {
			return "", ErrRateLimited
		}
		ph, _ := e.store.Register(session, s.value)
		text = strings.ReplaceAll(text, s.value, ph)
		agg.add(s.name, ph, n)
	}
	return text, nil
}

func (e *Engine) redactPatterns(session, text string, agg *aggregator, budget Budget) (string, error) {
	for _, d := range e.detectors {
		var err error
		text, err = applyDetector(e.store, agg, d, session, text, budget)
		if err != nil {
			return "", err
		}
	}
	return text, nil
}

// applyDetector replaces the value span of every match of d in text. Matches
// whose value already looks like a placeholder token are skipped so later
// passes (e.g. generic_assignment) never re-wrap an already-redacted secret.
//
// D-1: the skip must see through a QUOTE WRAPPING. For `token="sk-ant-…"`
// the named pattern mints PH for the bare key, but generic_assignment's
// quoted-value branch then captures `"PH"` WITH the quotes. Without the
// dequoted check the quoted placeholder registers as a NEW secret (double
// store entry), one reveal pass leaves the inner token unresolved (the shim
// does exactly one pass), and JSON quoting gets mangled. Skipping a
// quote-wrapped placeholder instead leaves `"PH"` verbatim, so a single
// reveal restores the original including its quotes.
func applyDetector(st *store.Store, agg *aggregator, d patterns.Detector, session, text string, budget Budget) (string, error) {
	locs := d.RE.FindAllStringSubmatchIndex(text, -1)
	if len(locs) == 0 {
		return text, nil
	}
	g := d.ValueGroup
	var sb strings.Builder
	last := 0
	wrote := false
	for _, loc := range locs {
		if 2*g+1 >= len(loc) || loc[2*g] < 0 {
			continue
		}
		start, end := loc[2*g], loc[2*g+1]
		val := text[start:end]
		if val == "" || isPlaceholderSpan(val) {
			continue
		}
		if !charge(budget, st, session, val) {
			return "", ErrRateLimited
		}
		ph, collision := st.Register(session, val)
		if collision {
			agg.addCollision(ph)
		}
		agg.add(d.Name, ph, 1)
		sb.WriteString(text[last:start])
		sb.WriteString(ph)
		last = end
		wrote = true
	}
	if !wrote {
		return text, nil
	}
	sb.WriteString(text[last:])
	return sb.String(), nil
}

// isPlaceholderSpan reports whether val is a placeholder token, either bare
// or wrapped in a matching pair of straight quotes (see D-1 note on
// applyDetector). Only a FULL single-placeholder payload counts; a quote
// pair around text that is not exactly one token stays a real value.
func isPlaceholderSpan(val string) bool {
	if store.IsPlaceholderShape(val) {
		return true
	}
	if len(val) >= 2 {
		if q := val[0]; (q == '"' || q == '\'') && val[len(val)-1] == q {
			return store.IsPlaceholderShape(val[1 : len(val)-1])
		}
	}
	return false
}

// aggregator collects findings keyed by (name, placeholder), preserving
// first-seen order for a stable response.
type aggregator struct {
	items            []Finding
	index            map[string]int
	collisions       int
	firstCollisionPH string
}

func (a *aggregator) add(name, ph string, n int) {
	key := name + "\x00" + ph
	if i, ok := a.index[key]; ok {
		a.items[i].Count += n
		return
	}
	a.index[key] = len(a.items)
	a.items = append(a.items, Finding{Name: name, Placeholder: ph, Count: n})
}

func (a *aggregator) addCollision(ph string) {
	a.collisions++
	if a.firstCollisionPH == "" {
		a.firstCollisionPH = ph
	}
}

func (a *aggregator) finish() []Finding {
	if a.items == nil {
		return []Finding{}
	}
	return a.items
}

func uniqueNames(findings []Finding) []string {
	set := make(map[string]bool, len(findings))
	names := make([]string, 0, len(findings))
	for _, f := range findings {
		if !set[f.Name] {
			set[f.Name] = true
			names = append(names, f.Name)
		}
	}
	sort.Strings(names)
	return names
}
