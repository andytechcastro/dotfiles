package platform

import (
	"encoding/hex"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestLoadPepperCreateThenLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app", "pepper")
	p1, err := LoadPepper(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(p1) != 32 {
		t.Fatalf("pepper len = %d, want 32", len(p1))
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := strings.TrimSpace(string(raw))
	if len(s) != 64 {
		t.Fatalf("file content = %q, want 64 hex chars", s)
	}
	if _, err := hex.DecodeString(s); err != nil {
		t.Fatalf("not hex: %v", err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Fatalf("pepper mode = %o, want 600", perm)
	}
	p2, err := LoadPepper(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(p1) != string(p2) {
		t.Fatal("reload changed pepper — placeholders would stop matching")
	}
}

func TestLoadPepperCorruptFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pepper")
	if err := os.WriteFile(path, []byte("not-hex-at-all"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPepper(path); err == nil {
		t.Fatal("corrupt pepper accepted")
	}
}

func TestParseKeyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".secrets_env")
	content := `# comment line

  # indented comment
export GITHUB_TOKEN="ghp_0123456789abcdef0123456789abcdef"
DB_PASSWORD='pw-with-single-quotes-here'
SHORT_TOKEN=tiny
NOT_A_PAIR
PATH=/usr/bin
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	pairs := parseKeyFile(path)
	got := map[string]string{}
	for _, kv := range pairs {
		got[kv[0]] = kv[1]
	}
	if got["GITHUB_TOKEN"] != "ghp_0123456789abcdef0123456789abcdef" {
		t.Fatalf("export/quote handling: %q", got["GITHUB_TOKEN"])
	}
	if got["DB_PASSWORD"] != "pw-with-single-quotes-here" {
		t.Fatalf("single quotes: %q", got["DB_PASSWORD"])
	}
	if got["SHORT_TOKEN"] != "tiny" {
		t.Fatalf("short value: %q", got["SHORT_TOKEN"])
	}
	if _, ok := got["NOT_A_PAIR"]; ok {
		t.Fatal("non-assignment line parsed")
	}
	if got["PATH"] != "/usr/bin" {
		t.Fatal("PATH lost")
	}
	// Length/name filtering happens in LoadSeeds, not the parser.
	if len(pairs) != 4 {
		t.Fatalf("pairs = %d, want 4: %v", len(pairs), pairs)
	}
}

func TestLoadSeeds(t *testing.T) {
	home := t.TempDir()
	envFile := filepath.Join(home, "extra.env")
	content := `SEEDTEST_FILE_TOKEN=from-file-value-0123456789abcdef
SEEDTEST_DUP_API=same-value-both-places-01234567
SEEDTEST_SHORT_KEY=tooshort
SEEDTEST_PLAINVAR=ignored-name-does-not-match-regex
`
	if err := os.WriteFile(envFile, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SECRETS_GUARD_FILES", envFile)
	t.Setenv("SEEDTEST_DUP_API", "same-value-both-places-01234567")
	t.Setenv("SEEDTEST_TOKEN", "from-env-value-0123456789abcdefgh")

	seeds := LoadSeeds(home)
	byName := map[string][]string{}
	for _, s := range seeds {
		byName[s.Name] = append(byName[s.Name], s.Value)
	}
	if vals := byName["env:SEEDTEST_TOKEN"]; len(vals) != 1 || vals[0] != "from-env-value-0123456789abcdefgh" {
		t.Fatalf("env seed = %v", vals)
	}
	if vals := byName["env:SEEDTEST_FILE_TOKEN"]; len(vals) != 1 {
		t.Fatalf("file seed = %v", vals)
	}
	if vals := byName["env:SEEDTEST_DUP_API"]; len(vals) != 1 || vals[0] != "same-value-both-places-01234567" {
		t.Fatalf("dup seed = %v", vals)
	}
	dupCount := 0
	for _, s := range seeds {
		if s.Value == "same-value-both-places-01234567" {
			dupCount++
		}
	}
	if dupCount != 1 {
		t.Fatalf("duplicate value registered %d times, want 1", dupCount)
	}
	if _, ok := byName["env:SEEDTEST_SHORT_KEY"]; ok {
		t.Fatal("value below MinSeedLen accepted")
	}
	if _, ok := byName["env:SEEDTEST_PLAINVAR"]; ok {
		t.Fatal("name not matching secret regex accepted")
	}
}

func TestLoadSeedsDefaultFile(t *testing.T) {
	home := t.TempDir()
	def := DefaultSeedFile(home) // tracks the production default by construction (R7)
	if err := os.WriteFile(def, []byte("SEEDTEST_DEFAULT_API=default-file-value-0123456789ab\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SECRETS_GUARD_FILES", "") // empty means default
	seeds := LoadSeeds(home)
	for _, s := range seeds {
		if s.Name == "env:SEEDTEST_DEFAULT_API" {
			return
		}
	}
	t.Fatal("default file seed missing")
}

// SG-10: substring noise (APIFY_*) must not seed; whole-segment hits still do.
func TestLoadSeedsAnchoredNames(t *testing.T) {
	home := t.TempDir()
	envFile := filepath.Join(home, "names.env")
	content := `APIFY_LOG_LEVEL=info-messages-here-1234567
APIFY_TIMEOUT_MILLIS=30000-and-padding-000000
GITHUB_SEEDTEST_TOKEN=segment-token-value-012345678
seedtestCREDENTIAL=camel-suffix-value-012345678901
`
	if err := os.WriteFile(envFile, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SECRETS_GUARD_FILES", envFile)
	seeds := LoadSeeds(home)
	got := map[string]bool{}
	for _, s := range seeds {
		got[s.Name] = true
	}
	if got["env:APIFY_LOG_LEVEL"] || got["env:APIFY_TIMEOUT_MILLIS"] {
		t.Fatalf("APIFY substring noise seeded: %v", got)
	}
	if !got["env:GITHUB_SEEDTEST_TOKEN"] {
		t.Fatal("segment-matched TOKEN not seeded")
	}
	if !got["env:seedtestCREDENTIAL"] {
		t.Fatal("camelCase CREDENTIAL suffix not seeded")
	}
}

// SG-03b: any group/other bits on a seeded file → stderr warning naming the
// path and mode ONLY — never the contents.
func TestLoadSeedsWarnsOnInsecureFileMode(t *testing.T) {
	home := t.TempDir()
	const canary = "world-readable-secret-value-0123456"

	run := func(t *testing.T, mode os.FileMode) string {
		t.Helper()
		path := filepath.Join(home, "keys_"+strconv.Itoa(int(mode))+".env")
		if err := os.WriteFile(path, []byte("SEEDTEST_TOKEN="+canary+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		t.Setenv("SECRETS_GUARD_FILES", path)

		var buf strings.Builder
		prev := log.Writer()
		log.SetOutput(&buf)
		defer log.SetOutput(prev)
		LoadSeeds(home)
		return buf.String()
	}

	t.Run("0644 warns", func(t *testing.T) {
		out := run(t, 0o644)
		if !strings.Contains(out, "keys_420.env") && !strings.Contains(out, ".env") {
			t.Fatalf("warning must name the path: %q", out)
		}
		if !strings.Contains(out, "644") {
			t.Fatalf("warning must name the mode: %q", out)
		}
		if strings.Contains(out, canary) {
			t.Fatal("warning leaked the secret value")
		}
	})

	t.Run("0600 stays quiet", func(t *testing.T) {
		out := run(t, 0o600)
		if strings.Contains(out, "WARNING") {
			t.Fatalf("clean mode produced a warning: %q", out)
		}
	})
}
