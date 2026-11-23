package server

import (
	"context"
	"net"
	"strings"
	"sync"
	"time"
)

// Reveal policy (SG-01) lives in the DAEMON, not the client shim. The shim's
// own allowlist is a convenience; this is the enforcement point. mcp__* tools
// are hard-denied: their outputs cross trust boundaries (remote MCP servers).
var revealAllow = map[string]struct{}{
	"bash":        {},
	"shell":       {},
	"edit":        {},
	"write":       {},
	"apply_patch": {},
	"multiedit":   {},
}

// revealDenial returns the audit reason when tool may not see plaintext.
// Empty/absent tools are rejected as unknown — no implicit grants.
func revealDenial(tool string) (reason string, denied bool) {
	if strings.HasPrefix(tool, "mcp__") {
		return "mcp_denied", true
	}
	if _, ok := revealAllow[tool]; !ok {
		return "tool_not_allowed", true
	}
	return "", false
}

// Per-connection token buckets (SG-02): burst/refill chosen so legitimate
// shim traffic never notices, but registration floods and reveal brute-forcing
// hit a hard ceiling. unix socket ⇒ one client per connection, so the
// net.Conn is a sound key; buckets ride the request context via ConnContext.
//
// registrationBurst is 512 (v0.2.1, was 200): the shim batches redaction in
// CHUNK=500 slices on ONE connection. When a fresh connection's first request
// is a full 500-secret chunk and the bucket is smaller than the chunk, the
// request honestly 429s and — in the shim's `open` mode — the WHOLE chunk
// passes through UNREDACTED (fail-open leak amplifier). A burst above the
// chunk size makes that worst case fit. Flood protection is preserved:
// sustained minting is still capped by registrationPerSec, and a budget
// overrun is always an honest 429 (never a silent partial-200).
const (
	registrationBurst  = 512.0 // new placeholders per conn, immediately
	registrationPerSec = 20.0  // sustained refill
	revealBurst        = 60.0  // reveal CALLS with ≥1 hit, per conn
	revealPerSec       = 10.0  // sustained refill
)

type tokenBucket struct {
	mu     sync.Mutex
	tokens float64
	burst  float64
	rate   float64 // refill per second
	last   time.Time
}

func newBucket(burst, rate float64) *tokenBucket {
	return &tokenBucket{tokens: burst, burst: burst, rate: rate, last: time.Now()}
}

func (b *tokenBucket) allow(n int) bool {
	if b == nil {
		return true
	}
	now := time.Now()
	b.mu.Lock()
	defer b.mu.Unlock()
	b.tokens = min(b.burst, b.tokens+b.rate*now.Sub(b.last).Seconds())
	b.last = now
	if b.tokens >= float64(n) {
		b.tokens -= float64(n)
		return true
	}
	return false
}

// connLimits holds the two buckets bound to one connection.
type connLimits struct {
	registrations *tokenBucket
	reveals       *tokenBucket
}

type connLimitsKey struct{}

// withConnLimits is the http.Server ConnContext hook: one fresh pair of
// buckets per accepted connection.
func withConnLimits(ctx context.Context, _ net.Conn) context.Context {
	return context.WithValue(ctx, connLimitsKey{}, &connLimits{
		registrations: newBucket(registrationBurst, registrationPerSec),
		reveals:       newBucket(revealBurst, revealPerSec),
	})
}

func limitsFrom(ctx context.Context) *connLimits {
	lim, _ := ctx.Value(connLimitsKey{}).(*connLimits)
	return lim
}

// registrationBudget adapts a connection's registration bucket to
// engine.Budget. nil buckets (servers without ConnContext) allow everything.
type registrationBudget struct{ b *tokenBucket }

func (r registrationBudget) Allow() bool { return r.b.allow(1) }

var _ interface{ Allow() bool } = registrationBudget{}
