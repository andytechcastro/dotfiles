// Package patterns holds the detection policy: which shapes of text count as
// secrets. Detection is a single pass per named regex; order defines
// precedence (earlier patterns claim text before later ones re-scan it).
//
// Every regex is RE2-safe (no backrefs, no lookaround). Each Detector names
// the submatch group whose span is replaced; group 0 means the whole match.
// A leading `(?s)`/`(?i)` flag does not count as a capture group.
package patterns

import "regexp"

// Detector is one compiled named secret pattern.
type Detector struct {
	Name       string
	RE         *regexp.Regexp
	ValueGroup int // submatch index to replace; 0 = whole match
}

// Detectors is the ordered regex-pass table.
var Detectors = []Detector{
	{Name: "private_key_block", RE: regexp.MustCompile(`(?s)(-----BEGIN [A-Z ]*PRIVATE KEY-----.{20,}?-----END [A-Z ]*PRIVATE KEY-----)`), ValueGroup: 0},
	{Name: "atlassian_token", RE: regexp.MustCompile(`ATATT[A-Za-z0-9_=.\-]{10,}`), ValueGroup: 0},
	{Name: "github_token", RE: regexp.MustCompile(`gh[pousr]_[A-Za-z0-9_]{36,}|github_pat_[A-Za-z0-9_]{22,}`), ValueGroup: 0},
	{Name: "aws_access_key", RE: regexp.MustCompile(`AKIA[0-9A-Z]{16}`), ValueGroup: 0},
	{Name: "google_api_key", RE: regexp.MustCompile(`AIza[0-9A-Za-z_\-]{35}`), ValueGroup: 0},
	{Name: "anthropic_key", RE: regexp.MustCompile(`sk-ant-[A-Za-z0-9_\-]{20,}`), ValueGroup: 0},
	{Name: "openai_key", RE: regexp.MustCompile(`sk-[pro-]?[A-Za-z0-9_\-]{20,}`), ValueGroup: 0},
	{Name: "slack_token", RE: regexp.MustCompile(`xox[baprs]-[A-Za-z0-9\-]{10,}`), ValueGroup: 0},
	{Name: "jwt", RE: regexp.MustCompile(`eyJ[A-Za-z0-9_\-]{10,}\.[A-Za-z0-9_\-]{10,}\.[A-Za-z0-9_\-]{5,}`), ValueGroup: 0},
	// bearer_token: group 1 is the credential only — the literal "Bearer "
	// prefix is preserved so downstream parsers keep understanding the header.
	{Name: "bearer_token", RE: regexp.MustCompile(`(?i)\bBearer\s+([A-Za-z0-9._~+/\-]{20,}={0,2})`), ValueGroup: 1},
	// generic_assignment: group 2 is the value — key name and separator stay.
	// Names cover cookie/credential/authorization/auth (SG-05) and bare key
	// with optional plurals; the optional quote before [+:=] lets JSON-style
	// "key": "value" match while keeping detection group-stable.
	//
	// D-3 (SEV-1): Go RE2 treats `_` as a word char, so `\btoken\b` can never
	// START mid-identifier — `DB_PASSWORD=`, `GITHUB_TOKEN=` etc. were
	// live-probed UNREDACTED. The optional non-capturing prefix
	// `(?:[A-Za-z0-9]+[_-])*` consumes the identifier segments ahead of the
	// term; the leading `\b` still anchors the whole name to a word
	// boundary, so substring noise inside a single word (monkey=, xpassword=)
	// stays unmatched. Prefix + terms are non-capturing/renumbering-stable:
	// the value group must remain group 2.
	{Name: "generic_assignment", RE: regexp.MustCompile(`(?i)\b(?:[A-Za-z0-9]+[_-])*(passwords?|secrets?|tokens?|api[_-]?keys?|cookies?|credentials?|authorizations?|auth|keys?)\b["']?\s*[=:]\s*("[^"\n]{8,}"|'[^'\n]{8,}'|[A-Za-z0-9+/=._\-\x21-\x7e]{12,})`), ValueGroup: 2},
}

// nameRE gates which env-var / file keys are seeded as literal secrets.
//
// Two branches, both case-insensitive:
//
//  1. Segment match: the term (optionally plural) must occupy a whole
//     underscore-delimited (or string-bounded) segment, e.g.
//     ATLASSIAN_API_TOKEN, DB_CREDENTIALS. Anchoring kills substring noise
//     like APIFY_LOG_LEVEL, which the old bare `api` alternation happily
//     registered (SG-10).
//  2. camelCase suffix match: the term ends the identifier right after an
//     alphanumeric char, catching EncryptionKey / accessToken style names —
//     plurals included (dbTokens, mySecrets).
//
// D-2 (SEV-3): plurals are optional here exactly as in generic_assignment —
// `DB_CREDENTIALS=` / `AUTHORIZATIONS=` were previously unseeded while the
// inline path caught their assignments. The two gates must stay aligned.
//
// NOTE: bare `session` is deliberately excluded as a term. Session ids and
// trace ids legitimately carry "SESSION" in their names everywhere (OTLP,
// W3C trace headers, framework env vars); seeding them would redact benign
// telemetry and break tools. Cookie/credential/authorization/auth already
// cover the credential-bearing names that motivated the ask (SG-05).
var nameRE = regexp.MustCompile(`(?i)(^|_)(token|secret|key|password|passwd|api|cookie|credential|authorization|auth)s?(_|$)|[a-z0-9](token|secret|key|password|passwd|api|cookie|credential|authorization|auth)s?$`)

// MinSeedLen is the shortest seed value considered worth registering.
const MinSeedLen = 16

// MatchesSecretName reports whether a variable name hints at a secret.
func MatchesSecretName(name string) bool { return nameRE.MatchString(name) }
