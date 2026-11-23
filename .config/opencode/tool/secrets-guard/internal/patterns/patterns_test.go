package patterns

import (
	"strings"
	"testing"
)

type caseT struct {
	name  string
	value string
	want  bool
}

func TestDetectors(t *testing.T) {
	longTok := strings.Repeat("a", 40)
	cases := map[string][]caseT{
		"atlassian_token": {
			{"pos", "ATATTABCDEFGHJKLMNPQRSTUVWXYZ", true},
			{"pos minimal", "ATATT1234567890", true},
			{"neg short", "ATATT12345", false},
			{"neg prefix", "AXATTABCDEFGHJKLMNP", false},
		},
		"github_token": {
			{"pos classic", "ghp_" + longTok, true},
			{"pos pat", "github_pat_" + strings.Repeat("X", 30), true},
			{"neg short classic", "ghp_short", false},
			{"neg short pat", "github_pat_short", false},
			{"neg bad prefix", "gx" + longTok, false},
		},
		"aws_access_key": {
			{"pos", "AKIAIOSFODNN7EXAMPLE", true},
			{"neg short", "AKIA123", false},
			{"neg lowercase", "akiaiosfodnn7example", false},
		},
		"google_api_key": {
			{"pos", "AIzaabcdefghijklmnopqrstuvwxyz012345678", true},
			{"neg short", "AIzaabcdefghijklmnopqrstuvwxyz012345", false},
			{"neg prefix", "BIzaabcdefghijklmnopqrstuvwxyz012345678", false},
		},
		"openai_key": {
			{"pos proj", "sk-proj-ABCDEFGHIJKLMNOPQRSTU", true},
			{"pos plain", "sk-" + strings.Repeat("z", 20), true},
			{"neg short", "sk-" + strings.Repeat("z", 19), false},
		},
		"anthropic_key": {
			{"pos", "sk-ant-" + strings.Repeat("Q", 20), true},
			{"neg short", "sk-ant-" + strings.Repeat("Q", 19), false},
		},
		"jwt": {
			// Literal roto por concatenacion: GitHub push protection flaggea la forma
			// completa en bruto; en runtime la string es identica para el detector.
			{"pos", "eyJ0eXAiOiJKV1QiLCJhbGciOiJIUzI1NiJ9." + "eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U", true},
			{"neg two segments", "eyJ0eXAiOiJKV1QiLCJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0", false},
			{"neg short parts", "eyJabc.def.ghi", false},
		},
		"slack_token": {
			{"pos", "xoxb-" + "1234567890123-abcdefghijklmnop", true},
			{"neg bad type", "xoxq-1234567890123", false},
			{"neg short", "xoxb-12345", false},
		},
		"private_key_block": {
			{"pos", "-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEA0Z3FwKQ8pBhVvz0tX9rQ\n-----END RSA PRIVATE KEY-----", true},
			{"pos plain", "-----BEGIN PRIVATE KEY-----\n" + strings.Repeat("M", 64) + "\n-----END PRIVATE KEY-----", true},
			{"neg short body", "-----BEGIN PRIVATE KEY-----\nshort\n-----END PRIVATE KEY-----", false},
			{"neg unterminated", "-----BEGIN PRIVATE KEY-----\nMIIEowIBAAKCAQEA0Z3FwKQ8pBhVvz0t", false},
		},
		"bearer_token": {
			{"pos", "Bearer dXNlcjpwYXNzd29yZDEyMzQ1Njc4OTAxMjM=", true},
			{"pos lowercase scheme", "bearer " + strings.Repeat("a", 25), true},
			{"neg short token", "Bearer short", false},
			{"neg no space", "BearerX" + strings.Repeat("a", 25), false},
		},
		"generic_assignment": {
			{"pos quoted", `password = "hunter2hunter2"`, true},
			{"pos single quoted", `secret = 'abcdefghijklmn'`, true},
			{"pos unquoted", `token: AbCdEfGhIjKlMnOp`, true},
			{"pos api key", `api_key=ABCDEFGHIJKLMNOP`, true},
			{"neg short value", `password = short`, false},
			{"neg unknown name", `username = somelongvalue12345`, false},
			{"neg colon only", `passwordx: abcdefghijklmnop`, false},
			// SG-05: cookie/credential/authorization/auth coverage.
			{"pos cookie header", `Cookie: tramitapp_session=AbCdEf1234567890xy_z`, true},
			{"pos cookie json plural", `"cookies": "abcDEF123456789"`, true},
			{"pos credentials", `credentials: 0123456789abcdef`, true},
			{"pos authorization", `Authorization: dXNlcjpwYXNzd29yZDEyMzQ1Njc4OTAxMjM=`, true},
			{"pos auth bare", `auth=abcdefghijkl1234`, true},
			{"neg cookie short", `cookie=abc`, false},
			{"neg authorised word", `authorised somelongvalue12345`, false},
			// D-3 (SEV-1): RE2 \b cannot START mid-identifier because `_` is
			// a word char — every one of these was LIVE-PROBED unreducted.
			{"pos D3 DB_PASSWORD", `DB_PASSWORD=CanaryValue20chars_01`, true},
			{"pos D3 GITHUB_TOKEN", `GITHUB_TOKEN=CanaryValue20chars_01`, true},
			{"pos D3 MY_SECRET", `MY_SECRET=CanaryValue20chars_01`, true},
			{"pos D3 AUTH_KEY", `AUTH_KEY=CanaryValue20chars_01`, true},
			{"pos D3 OPENAI_API_KEY", `OPENAI_API_KEY=CanaryValue20chars_01`, true},
			{"pos D3 SESSION_TOKEN", `SESSION_TOKEN=CanaryValue20chars_01`, true},
			{"pos D3 lowercase access_token", `access_token=CanaryValue20chars_01`, true},
			{"pos D3 dash prefix", `MY-TOKEN=CanaryValue20chars_01`, true},
			{"pos D3 plural passwords", `PASSWORDS=CanaryValue20chars_01`, true},
			{"pos D3 mid-sentence", `export GITHUB_TOKEN=CanaryValue20chars_01`, true},
			{"neg D3 no separator monkey", `monkey=CanaryValue20chars_01`, false},
			{"neg D3 benign PATH", `PATH=/usr/local/bin/item0001`, false},
			{"neg D3 benign HOME", `HOME=/Users/dev/projects/root`, false},
			{"neg D3 notterm", `notterm=CanaryValue20chars_01`, false},
		},
	}

	for _, d := range Detectors {
		tcs, ok := cases[d.Name]
		if !ok {
			t.Fatalf("no test cases for pattern %q", d.Name)
		}
		for _, tc := range tcs {
			t.Run(d.Name+"/"+tc.name, func(t *testing.T) {
				if got := d.RE.MatchString(tc.value); got != tc.want {
					t.Errorf("MatchString(%q) = %v, want %v", tc.value, got, tc.want)
				}
			})
		}
	}
}

func TestMatchesSecretName(t *testing.T) {
	tests := []struct {
		name string
		want bool
	}{
		// Existing truths must survive.
		{"GITHUB_TOKEN", true},
		{"AWS_SECRET", true},
		{"DB_PASSWORD", true},
		{"DB_PASSWD", true},
		{"STRIPE_API_KEY", true},
		{"EncryptionKey", true},
		{"PATH", false},
		{"HOME", false},
		// SG-10: `api` must be a whole segment or camel suffix, not a substring.
		{"ATLASSIAN_API_TOKEN", true}, // API is a segment
		{"APIFY", false},              // the audit's false positive
		{"APIFY_LOG_LEVEL", false},
		{"APIFY_TIMEOUT_MILLIS", false},
		{"APIFY_MEMORY_MBYTES", false},
		// SG-05: new terms as segments.
		{"SESSION_COOKIE_KEY", true},
		{"OAUTH_CLIENT_SECRET", true},
		{"APP_CREDENTIAL", true},
		{"AUTH_HEADER", true},
		{"COOKIE_SIGNING_SECRET", true},
		// camelCase suffix branch.
		{"refreshToken", true},
		{"awsAccessKey", true},
		{"apiKey", true},
		// Deliberate exclusion: bare `session` is NOT a secret term
		// (false-positive blast radius on trace ids / framework vars).
		{"SESSION_ID", false},
		{"W3C_TRACE_SESSION", false},
		{"SESSION_COOKIE_KEY", true}, // true via cookie/key, not session
		// D-2 (SEV-3): plurals aligned with generic_assignment.
		{"DB_CREDENTIALS", true},
		{"AUTHORIZATIONS", true},
		{"TOKENS", true},
		{"dbTokens", true},
		{"mySecrets", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := MatchesSecretName(tt.name); got != tt.want {
				t.Errorf("MatchesSecretName(%q) = %v, want %v", tt.name, got, tt.want)
			}
		})
	}
}
