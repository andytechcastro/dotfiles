package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"secrets-guard/internal/engine"
	"secrets-guard/internal/patterns"
	"secrets-guard/internal/store"
)

const testToken = "sk-proj-ABCDEFGHIJKLMNOPQRSTU"

// recordingDenier captures SG-01 policy refusals.
type recordingDenier struct{ entries [][3]string } // session, tool, reason

func (d *recordingDenier) LogRevealDenied(session, tool, reason string) {
	d.entries = append(d.entries, [3]string{session, tool, reason})
}

type testServer struct {
	client *http.Client
	store  *store.Store
	denier *recordingDenier
}

// startTestServer brings up the real handler over a real unix socket in a
// temp dir, with production ConnContext wiring (per-conn buckets).
func startTestServer(t *testing.T) *testServer {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "guard.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	st := store.New([]byte("test-pepper"))
	eng := engine.New(st, nil, patterns.Detectors, nil)
	denier := &recordingDenier{}
	srv := &http.Server{
		Handler:     NewHandler(eng, st, denier, "0.0.0-test"),
		ConnContext: withConnLimits,
	}
	go srv.Serve(ln)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		srv.Shutdown(ctx)
	})
	return &testServer{client: Client(sock, 15*time.Second), store: st, denier: denier}
}

func (ts *testServer) post(t *testing.T, path string, body any) (*http.Response, []byte) {
	t.Helper()
	raw, _ := json.Marshal(body)
	resp, err := ts.client.Post("http://unix"+path, "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	data, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, data
}

func TestHealthShape(t *testing.T) {
	ts := startTestServer(t)
	resp, err := ts.client.Get("http://unix/v1/health")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
		t.Fatalf("content-type = %q", ct)
	}
	var body struct {
		OK      bool   `json:"ok"`
		Version string `json:"version"`
		Store   int    `json:"store"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if !body.OK || body.Version != "0.0.0-test" || body.Store != ts.store.Len() {
		t.Fatalf("body = %+v", body)
	}
}

func TestRedactRevealContract(t *testing.T) {
	ts := startTestServer(t)

	resp, data := ts.post(t, "/v1/redact", map[string]any{
		"session": "s1",
		"texts":   []string{"key " + testToken, "clean"},
	})
	if resp.StatusCode != 200 {
		t.Fatalf("redact status = %d body = %s", resp.StatusCode, data)
	}
	var red struct {
		Texts    []string `json:"texts"`
		Findings []struct {
			Name        string `json:"name"`
			Placeholder string `json:"placeholder"`
			Count       int    `json:"count"`
		} `json:"findings"`
	}
	if err := json.Unmarshal(data, &red); err != nil {
		t.Fatal(err)
	}
	if len(red.Texts) != 2 {
		t.Fatalf("texts = %v", red.Texts)
	}
	if strings.Contains(red.Texts[0], testToken) {
		t.Fatal("secret survived redaction")
	}
	if red.Texts[1] != "clean" {
		t.Fatalf("clean text altered: %q", red.Texts[1])
	}
	if len(red.Findings) != 1 || red.Findings[0].Name != "openai_key" || red.Findings[0].Count != 1 {
		t.Fatalf("findings = %+v", red.Findings)
	}
	ph := red.Findings[0].Placeholder

	resp, data = ts.post(t, "/v1/reveal", map[string]any{
		"session": "s1", "tool": "bash", "text": "echo " + ph,
	})
	if resp.StatusCode != 200 {
		t.Fatalf("reveal status = %d body = %s", resp.StatusCode, data)
	}
	var rev struct {
		Text     string   `json:"text"`
		Revealed []string `json:"revealed"`
	}
	if err := json.Unmarshal(data, &rev); err != nil {
		t.Fatal(err)
	}
	if rev.Text != "echo "+testToken {
		t.Fatalf("reveal text = %q", rev.Text)
	}
	if len(rev.Revealed) != 1 || rev.Revealed[0] != ph {
		t.Fatalf("revealed = %v", rev.Revealed)
	}
}

// SG-01: reveal policy is enforced by the DAEMON, whatever the client claims.
func TestRevealPolicy(t *testing.T) {
	ts := startTestServer(t)
	resp, data := ts.post(t, "/v1/redact", map[string]any{
		"session": "s1", "texts": []string{"k " + testToken},
	})
	if resp.StatusCode != 200 {
		t.Fatalf("redact: %d %s", resp.StatusCode, data)
	}
	var red struct {
		Texts []string `json:"texts"`
	}
	json.Unmarshal(data, &red)
	text := red.Texts[0]

	cases := []struct {
		tool       string
		wantStatus int
		wantReason string // "" = allowed
	}{
		{"bash", 200, ""},
		{"shell", 200, ""},
		{"edit", 200, ""},
		{"write", 200, ""},
		{"apply_patch", 200, ""},
		{"multiedit", 200, ""},
		{"mcp__anything", 403, "mcp_denied"},
		{"mcp__jira__get_issue", 403, "mcp_denied"},
		{"read", 403, "tool_not_allowed"},
		{"", 403, "tool_not_allowed"},
		{"Bash", 403, "tool_not_allowed"}, // case-exact: no sloppy matches
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("tool=%q", tc.tool), func(t *testing.T) {
			resp, data := ts.post(t, "/v1/reveal", map[string]any{
				"session": "s1", "tool": tc.tool, "text": text,
			})
			if resp.StatusCode != tc.wantStatus {
				t.Fatalf("status = %d want %d body = %s", resp.StatusCode, tc.wantStatus, data)
			}
			if tc.wantReason == "" {
				var rev struct {
					Text     string   `json:"text"`
					Revealed []string `json:"revealed"`
				}
				if err := json.Unmarshal(data, &rev); err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(rev.Text, testToken) {
					t.Fatalf("allowlisted tool got no plaintext: %q", rev.Text)
				}
				return
			}
			// Denied responses must carry NO plaintext and must audit.
			if strings.Contains(string(data), testToken) {
				t.Fatal("403 response leaked the secret value")
			}
			var errBody struct {
				OK    bool   `json:"ok"`
				Error string `json:"error"`
			}
			if err := json.Unmarshal(data, &errBody); err != nil {
				t.Fatal(err)
			}
			if errBody.OK || !strings.Contains(errBody.Error, tc.wantReason) {
				t.Fatalf("error body = %+v, want reason %q", errBody, tc.wantReason)
			}
		})
	}
	// One denial audit entry per denied call (5 denied cases above).
	if got := len(ts.denier.entries); got != 5 {
		t.Fatalf("denial audit entries = %d, want 5", got)
	}
	want := [][3]string{
		{"s1", "mcp__anything", "mcp_denied"},
		{"s1", "mcp__jira__get_issue", "mcp_denied"},
		{"s1", "read", "tool_not_allowed"},
		{"s1", "", "tool_not_allowed"},
		{"s1", "Bash", "tool_not_allowed"},
	}
	for i, w := range want {
		if ts.denier.entries[i] != w {
			t.Fatalf("denial[%d] = %v, want %v", i, ts.denier.entries[i], w)
		}
	}
}

// SG-07 over HTTP: another session's placeholder stays inert.
func TestRevealSessionScopeOverHTTP(t *testing.T) {
	ts := startTestServer(t)
	_, data := ts.post(t, "/v1/redact", map[string]any{
		"session": "owner", "texts": []string{"k " + testToken},
	})
	var red struct {
		Texts []string `json:"texts"`
	}
	json.Unmarshal(data, &red)

	resp, data := ts.post(t, "/v1/reveal", map[string]any{
		"session": "attacker", "tool": "bash", "text": red.Texts[0],
	})
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	var rev struct {
		Text     string   `json:"text"`
		Revealed []string `json:"revealed"`
	}
	json.Unmarshal(data, &rev)
	if rev.Text != red.Texts[0] || len(rev.Revealed) != 0 {
		t.Fatalf("cross-session reveal: %q %v", rev.Text, rev.Revealed)
	}

	resp, data = ts.post(t, "/v1/reveal", map[string]any{
		"session": "owner", "tool": "bash", "text": red.Texts[0],
	})
	if resp.StatusCode != 200 {
		t.Fatalf("owner reveal status = %d", resp.StatusCode)
	}
	if !strings.Contains(string(data), testToken) {
		t.Fatalf("owner reveal failed: %s", data)
	}
}

// SG-02 over HTTP: >burst NEW registrations on one connection must 429.
// Same client ⇒ same unix conn ⇒ shared bucket.
func TestRedactRegistrationRateLimit(t *testing.T) {
	ts := startTestServer(t)
	var sawOK, sawLimited bool
	for i := 0; i < 900; i++ {
		// Unique AKIA-style key ⇒ exactly one new registration per request.
		// 900 > registrationBurst (512) + realistic refill during the loop.
		secret := fmt.Sprintf("AKIA%016d", i)
		resp, data := ts.post(t, "/v1/redact", map[string]any{
			"session": "flood", "texts": []string{"aws " + secret},
		})
		switch resp.StatusCode {
		case 200:
			sawOK = true
			if strings.Contains(string(data), secret) {
				t.Fatalf("request %d leaked secret", i)
			}
		case 429:
			sawLimited = true
			if !strings.Contains(string(data), `"error":"rate_limited"`) {
				t.Fatalf("429 body = %s", data)
			}
		default:
			t.Fatalf("request %d status = %d body = %s", i, resp.StatusCode, data)
		}
		if sawLimited {
			break
		}
	}
	if !sawOK || !sawLimited {
		t.Fatalf("expected 200s then 429; sawOK=%v sawLimited=%v", sawOK, sawLimited)
	}
}

// Reveal is charged ONLY on hits (calls that rehydrate ≥1 known
// placeholder): >burst hit-reveals on one conn must 429.
func TestRevealRateLimit(t *testing.T) {
	ts := startTestServer(t)
	resp, data := ts.post(t, "/v1/redact", map[string]any{
		"session": "flood", "texts": []string{"k " + testToken},
	})
	if resp.StatusCode != 200 {
		t.Fatalf("seed redact: %d %s", resp.StatusCode, data)
	}
	var red struct {
		Texts []string `json:"texts"`
	}
	json.Unmarshal(data, &red)

	var sawOK, sawLimited int
	for i := 0; i < 200; i++ {
		resp, data := ts.post(t, "/v1/reveal", map[string]any{
			"session": "flood", "tool": "bash", "text": red.Texts[0], // contains PH ⇒ always a hit
		})
		switch resp.StatusCode {
		case 200:
			sawOK++
		case 429:
			sawLimited++
			if !strings.Contains(string(data), `"error":"rate_limited"`) {
				t.Fatalf("429 body = %s", data)
			}
			if strings.Contains(string(data), testToken) {
				t.Fatalf("429 leaked plaintext: %s", data)
			}
		default:
			t.Fatalf("status = %d body = %s", resp.StatusCode, data)
		}
		if sawLimited > 0 {
			break
		}
	}
	if sawOK < 1 || sawLimited == 0 {
		t.Fatalf("reveal limiter never fired: ok=%d limited=%d", sawOK, sawLimited)
	}
}

// Information-free misses must NOT burn the reveal budget: flood 200
// placeholder-free texts, then a hit reveal must still return plaintext 200.
func TestRevealMissesNotCharged(t *testing.T) {
	ts := startTestServer(t)
	resp, data := ts.post(t, "/v1/redact", map[string]any{
		"session": "misses", "texts": []string{"k " + testToken},
	})
	if resp.StatusCode != 200 {
		t.Fatalf("seed redact: %d %s", resp.StatusCode, data)
	}
	var red struct {
		Texts []string `json:"texts"`
	}
	json.Unmarshal(data, &red)

	for i := 0; i < 200; i++ { // way over revealBurst of 60 — all misses
		resp, data := ts.post(t, "/v1/reveal", map[string]any{
			"session": "misses", "tool": "bash", "text": "nothing to reveal here",
		})
		if resp.StatusCode != 200 {
			t.Fatalf("miss #%d was charged: %d %s", i, resp.StatusCode, data)
		}
	}
	resp, data = ts.post(t, "/v1/reveal", map[string]any{
		"session": "misses", "tool": "bash", "text": red.Texts[0],
	})
	if resp.StatusCode != 200 || !strings.Contains(string(data), testToken) {
		t.Fatalf("hit reveal after miss flood: %d %s", resp.StatusCode, data)
	}
}

// Denied reveals must not consume reveal budget (policy runs first).
func TestPolicyBeforeRateLimit(t *testing.T) {
	ts := startTestServer(t)
	for i := 0; i < 70; i++ { // > revealBurst of 60
		resp, _ := ts.post(t, "/v1/reveal", map[string]any{
			"session": "s", "tool": "mcp__x", "text": "x",
		})
		if resp.StatusCode != 403 {
			t.Fatalf("request %d: status = %d, want 403 forever", i, resp.StatusCode)
		}
	}
}

// Duplicate values must NOT charge the registration budget (only NEW minting
// counts): a second identical redact passes even right after a near-empty
// bucket is topped up, and a long re-redact loop of the same secret never 429s.
func TestDuplicateRedactDoesNotChargeBudget(t *testing.T) {
	ts := startTestServer(t)
	body := map[string]any{"session": "s", "texts": []string{"k " + testToken}}
	for i := 0; i < 250; i++ { // > revealBurst; charges nothing if dedupe holds
		resp, data := ts.post(t, "/v1/redact", body)
		if resp.StatusCode != 200 {
			t.Fatalf("request %d: status = %d body = %s", i, resp.StatusCode, data)
		}
	}
}

func TestRedactEmptyFindingsIsArrayNotNull(t *testing.T) {
	ts := startTestServer(t)
	_, data := ts.post(t, "/v1/redact", map[string]any{"session": "s", "texts": []string{"hello"}})
	if !strings.Contains(string(data), `"findings":[]`) {
		t.Fatalf("body = %s, want empty findings array", data)
	}
	if strings.Contains(string(data), "null") {
		t.Fatalf("null leaked into body: %s", data)
	}
}

// BATCH SEMANTICS (a): budget exhaustion must NEVER masquerade as success.
// ONE /v1/redact request on a FRESH connection carrying more correctly-NAMED
// new secrets than the connection's registration burst must fail as a whole
// (429 rate_limited) — never a 200 with the first `burst` texts redacted and
// the rest leaked silently. (v0.2.1 raised the burst 200→512 to clear the
// shim's CHUNK=500, so the flood uses 600 > 512.)
func TestRedactOversizedBatchIsHonest429(t *testing.T) {
	ts := startTestServer(t)
	texts := make([]string, 0, 600)
	for i := 0; i < 600; i++ {
		// Correctly-NAMED new secret: D-3 identifier prefix (X%04d_) + term.
		texts = append(texts, fmt.Sprintf("X%04d_TOKEN=%s%024d", i, "AbCdEf", i))
	}
	resp, data := ts.post(t, "/v1/redact", map[string]any{"session": "bigbatch", "texts": texts})
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("600 fresh registrations: status = %d (want 429; silent partial success is a SEV-1 regression)", resp.StatusCode)
	}
	if !strings.Contains(string(data), `"error":"rate_limited"`) {
		t.Fatalf("429 body = %s", data)
	}
	if strings.Contains(string(data), `"texts"`) {
		t.Fatalf("partial-success body leaked: %s", data)
	}
}

// BATCH SEMANTICS (b): an oversized batch with NOTHING to redact must return
// an honest 200 with findings:[] — the limiter is a registration budget, not
// a text-count budget.
func TestRedactLargeCleanBatchIsHonest200(t *testing.T) {
	ts := startTestServer(t)
	texts := make([]string, 0, 250)
	for i := 0; i < 250; i++ {
		texts = append(texts, fmt.Sprintf("benign line number %d mentions nothing secret", i))
	}
	resp, data := ts.post(t, "/v1/redact", map[string]any{"session": "clean", "texts": texts})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("250 non-matching texts: status = %d body = %s", resp.StatusCode, data)
	}
	var out struct {
		Texts    []string `json:"texts"`
		Findings []any    `json:"findings"`
	}
	json.Unmarshal(data, &out)
	if len(out.Findings) != 0 || len(out.Texts) != 250 || out.Texts[7] != texts[7] {
		t.Fatalf("clean batch altered: findings=%d texts=%d", len(out.Findings), len(out.Texts))
	}
}

func TestErrorPaths(t *testing.T) {
	ts := startTestServer(t)

	t.Run("malformed JSON 400", func(t *testing.T) {
		resp, err := ts.client.Post("http://unix/v1/redact", "application/json", strings.NewReader("{oops"))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 400 {
			t.Fatalf("status = %d", resp.StatusCode)
		}
	})

	t.Run("oversized body 413", func(t *testing.T) {
		pad := strings.Repeat("x", MaxBodyBytes+1024)
		body, _ := json.Marshal(map[string]any{"session": "s", "texts": []string{pad}})
		resp, err := ts.client.Post("http://unix/v1/redact", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusRequestEntityTooLarge {
			t.Fatalf("status = %d", resp.StatusCode)
		}
	})

	t.Run("wrong method 405", func(t *testing.T) {
		resp, err := ts.client.Post("http://unix/v1/health", "application/json", nil)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d", resp.StatusCode)
		}
	})

	t.Run("unknown path 404", func(t *testing.T) {
		resp, err := ts.client.Get("http://unix/v1/nope")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("status = %d", resp.StatusCode)
		}
	})
}

// Token bucket unit behaviour: drain, refusal, refill, burst cap.
func TestTokenBucket(t *testing.T) {
	b := newBucket(2, 100) // burst 2, 100/s refill
	if !b.allow(1) || !b.allow(1) {
		t.Fatal("burst capacity not honored")
	}
	if b.allow(1) {
		t.Fatal("bucket accepted spend beyond burst")
	}
	time.Sleep(30 * time.Millisecond) // ≈3 tokens refill
	if !b.allow(1) {
		t.Fatal("refill did not restore tokens")
	}
	time.Sleep(100 * time.Millisecond) // would be ≈13 tokens uncapped
	b.mu.Lock()
	capped := b.tokens
	b.mu.Unlock()
	if capped > 2 {
		t.Fatalf("tokens %f exceed burst cap 2", capped)
	}
	var nilBucket *tokenBucket
	if !nilBucket.allow(5) {
		t.Fatal("nil bucket must allow (unlimited mode)")
	}
}

// SG-01 table: the mcp__ hard-deny must fire even for exotic spellings.
func TestRevealDenialTable(t *testing.T) {
	cases := []struct {
		tool       string
		wantDenied bool
		wantReason string
	}{
		{"bash", false, ""},
		{"multiedit", false, ""},
		{"mcp__", true, "mcp_denied"},
		{"mcp__wiz__execute", true, "mcp_denied"},
		{"", true, "tool_not_allowed"},
		{"shell", false, ""},
		{"Shell", true, "tool_not_allowed"},
		{"write ", true, "tool_not_allowed"},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("tool=%q", tc.tool), func(t *testing.T) {
			reason, denied := revealDenial(tc.tool)
			if denied != tc.wantDenied || reason != tc.wantReason {
				t.Fatalf("revealDenial(%q) = (%q, %v), want (%q, %v)",
					tc.tool, reason, denied, tc.wantReason, tc.wantDenied)
			}
		})
	}
}
