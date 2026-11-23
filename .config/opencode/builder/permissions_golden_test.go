package main

// Permissions single-source regression suite (T7).
//
// Nothing in here calls main(), so the emitter's guard never runs by accident and
// no repo file is ever written: every emission lands in a t.TempDir() sandbox
// whose relative paths (templates/agent, ../prompts, ../agent) are wired inside
// the sandbox. The oracle for byte-exactness is the repo's own agent/ dir, read
// from the caller's directory so it resolves the same in the repo and in a copy.
//
// Layout of the proof:
//   TestPermissionsBlockByteExact  A/B: same emitter, two layouts (fragment
//                                  inlined vs {file:} directive) -> 15/15 bytes,
//                                  and the directive build vs the on-disk
//                                  artifacts the owner verified.
//   TestPermissionsFanOut          one edit to the fragment moves 7/7 at once
//                                  and touches none of the other 8.
//   TestPermissionsPreflightMutations  the drift cases that used to exit 0 die.
//   TestPermissionsGolden          pins the fragment by sha: an anti-tautology
//                                  anchor, because comparing the emitter against
//                                  the last emitted bytes is self-fulfilling.
//
// BYTE-EXACTNESS CONTRACT (also stated in AGENTS.md, and the reason the fragment
// carries no header comment of its own): the shared fragment is spliced VERBATIM
// in place of a directive that sits on a line by itself, so it MUST NOT end with
// a newline. A trailing newline inserts a blank line before the closing '---' in
// all 7 technical artifacts (measured: 0/7 byte-exact). preflightPermissions()
// aborts the build on it; editors that "fix" missing final newlines will trip it.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// goldenPermissionsSHA is sha256 of templates/permissions/technical.yaml as the
// refactor landed it. Deliberate rule change = update this constant in review.
const goldenPermissionsSHA = "23ed24169f4fc073bcb990caf189b787092c4e0c2f3ae2d76b6b788f1c9a0e87"

var (
	callerDir   = func() string { _, f, _, _ := runtime.Caller(0); return filepath.Dir(f) }()
	realAgents  = filepath.Join(callerDir, "..", "agent")
	realPrompts = func() string { p, _ := filepath.Abs(filepath.Join(callerDir, "..", "prompts")); return p }()
)

func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	return b
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, mustRead(t, from), 0o644); err != nil {
		t.Fatal(err)
	}
}

// sandbox builds a throwaway emitter tree. inline=true splices the fragment back
// into the 7 technical templates and omits the fragment file (the pre-refactor
// shape); inline=false keeps the {file:} directive as the repo has it.
func sandbox(t *testing.T, inline bool) string {
	t.Helper()
	root := t.TempDir()
	builder := filepath.Join(root, "builder")
	agentDir := filepath.Join(builder, TemplatesDir, "agent")
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realPrompts, filepath.Join(root, "prompts")); err != nil {
		t.Fatalf("symlink prompts: %v", err)
	}
	copyFile(t, filepath.Join(callerDir, TemplatesDir, "model_profiles.json"), filepath.Join(builder, TemplatesDir, "model_profiles.json"))
	entries, err := os.ReadDir(filepath.Join(callerDir, TemplatesDir, "agent"))
	if err != nil {
		t.Fatal(err)
	}
	frag := mustRead(t, filepath.Join(callerDir, permissionsSourceRel))
	n := 0
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		src := filepath.Join(callerDir, TemplatesDir, "agent", e.Name())
		dst := filepath.Join(agentDir, e.Name())
		if !inline || !isTechnicalAgent(e.Name()) {
			copyFile(t, src, dst)
			continue
		}
		text := string(mustRead(t, src))
		if strings.Count(text, permissionsDirective) != 1 {
			t.Fatalf("%s: expected exactly one %s, found %d — the repo layout is not what this test assumes", e.Name(), permissionsDirective, strings.Count(text, permissionsDirective))
		}
		if strings.HasSuffix(string(frag), "\n") {
			t.Fatal("fragment ends with a newline: byte-exactness contract already broken on disk")
		}
		if err := os.WriteFile(dst, []byte(strings.Replace(text, permissionsDirective, string(frag), 1)), 0o644); err != nil {
			t.Fatal(err)
		}
		n++
	}
	if inline && n != len(technicalPermissionAgents) {
		t.Fatalf("inlined %d templates, want %d", n, len(technicalPermissionAgents))
	}
	if !inline {
		copyFile(t, filepath.Join(callerDir, permissionsSourceRel), filepath.Join(builder, permissionsSourceRel))
	}
	if err := os.MkdirAll(filepath.Join(root, "agent"), 0o755); err != nil {
		t.Fatal(err)
	}
	return builder
}

func isTechnicalAgent(name string) bool {
	for _, n := range technicalPermissionAgents {
		if n == name {
			return true
		}
	}
	return false
}

// emit runs the real emitter (processAgents, no guard) inside a sandbox and
// returns the bytes it wrote, keyed by file name.
func emit(t *testing.T, builder string) map[string][]byte {
	t.Helper()
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(builder); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := os.Chdir(old); err != nil {
			t.Errorf("restore cwd: %v", err)
		}
	}()
	if err := loadModelProfile(); err != nil {
		t.Fatalf("loadModelProfile in sandbox: %v", err)
	}
	if err := processAgents(); err != nil {
		t.Fatalf("processAgents: %v", err)
	}
	out := map[string][]byte{}
	names, err := os.ReadDir(filepath.Join(builder, OutputDir, "agent"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range names {
		if e.IsDir() {
			continue
		}
		out[e.Name()] = mustRead(t, filepath.Join(builder, OutputDir, "agent", e.Name()))
	}
	if len(out) == 0 {
		t.Fatal("emitter produced nothing")
	}
	return out
}

func TestPermissionsBlockByteExact(t *testing.T) {
	literal := emit(t, sandbox(t, true))
	withDir := emit(t, sandbox(t, false))
	if len(literal) != len(withDir) {
		t.Fatalf("artifact count changed: literal=%d include=%d", len(literal), len(withDir))
	}
	same, tech := 0, 0
	for name, want := range literal {
		got, ok := withDir[name]
		if !ok {
			t.Errorf("%s: not emitted by the directive build", name)
			continue
		}
		if bytes.Equal(want, got) {
			same++
		} else {
			t.Errorf("%s: NOT byte-identical (literal=%dB include=%dB) — %s", name, len(want), len(got), firstDelta(want, got))
		}
		if isTechnicalAgent(name) {
			tech++
		}
	}
	t.Logf("A/B emission: %d/%d byte-identical (%d technical, %d other)", same, len(literal), tech, len(literal)-tech)

	// Oracle the ticket demands: the directive build vs the artifacts on disk.
	oracle, disk := 0, 0
	for name, got := range withDir {
		p := filepath.Join(realAgents, name)
		want, err := os.ReadFile(p)
		if err != nil {
			t.Errorf("oracle missing: cannot read %s (%v) — build the repo once to seed it", p, err)
			continue
		}
		disk++
		if bytes.Equal(want, got) {
			oracle++
			continue
		}
		t.Errorf("%s: emitted bytes differ from the on-disk artifact (%d vs %d B) — %s", name, len(got), len(want), firstDelta(want, got))
	}
	t.Logf("on-disk oracle: %d/%d byte-identical against %s", oracle, disk, realAgents)
}

// firstDelta localises a mismatch: line number, and whether it lands inside the
// permissions block (the refactor's fault) or in a prompt body (staleness elsewhere).
func firstDelta(a, b []byte) string {
	la, lb := strings.Split(string(a), "\n"), strings.Split(string(b), "\n")
	for i := 0; i < len(la) && i < len(lb); i++ {
		if la[i] != lb[i] {
			inBlock := strings.Contains(la[i], "- { action: ") || strings.HasPrefix(strings.TrimSpace(la[i]), "permissions:")
			return "first delta at line " + itoa(i+1) +
				"; in-block=" + boolStr(inBlock) +
				"; want=" + trim(la[i]) + " || got=" + trim(lb[i])
		}
	}
	return "same lines, differ in length/trailing bytes (a=" + itoa(len(a)) + " b=" + itoa(len(b)) + ")"
}

func boolStr(b bool) string { return "" + map[bool]string{true: "true", false: "false"}[b] }
func trim(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 60 {
		return s[:60] + "…"
	}
	return s
}
func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var d []byte
	for i > 0 {
		d = append([]byte{byte('0' + i%10)}, d...)
		i /= 10
	}
	return string(d)
}

func TestPermissionsFanOut(t *testing.T) {
	before := emit(t, sandbox(t, false))
	src := string(mustRead(t, filepath.Join(callerDir, permissionsSourceRel)))
	tree := sandbox(t, false)
	// One deliberate rule added upstream. The count guard is a build-time check
	// and processAgents does not run it, so the emission shows pure fan-out.
	if err := os.WriteFile(filepath.Join(tree, permissionsSourceRel), []byte(src+"\n  - { action: websearch, resource: \"zz-canary-fanout*\", effect: deny }"), 0o644); err != nil {
		t.Fatal(err)
	}
	after := emit(t, tree)
	for name, b := range before {
		a, ok := after[name]
		if !ok {
			t.Fatalf("%s: disappeared", name)
		}
		changed := !bytesEqual(b, a)
		if isTechnicalAgent(name) && !changed {
			t.Errorf("%s: technical agent ignored the fragment edit — it is not reading the shared source", name)
		}
		if !isTechnicalAgent(name) && changed {
			t.Errorf("%s: non-technical agent changed from a technical-fragment edit", name)
		}
		if isTechnicalAgent(name) && !strings.Contains(string(a), "zz-canary-fanout") {
			t.Errorf("%s: canary rule absent", name)
		}
	}
	t.Logf("fan-out: one fragment rule reached every technical agent and no other artifact")
}

func bytesEqual(a, b []byte) bool { return string(a) == string(b) }

// TestPermissionsPreflightMutations: each mutation must abort the build, naming
// file and reason. Before the guard all of these exited 0; the reverted-literal
// case exited 0 with zero warnings and shipped the stale copy.
func TestPermissionsPreflightMutations(t *testing.T) {
	root := t.TempDir()
	builder := filepath.Join(root, "builder")
	if err := os.Symlink(realPrompts, filepath.Join(root, "prompts")); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{filepath.Join(builder, TemplatesDir, "agent"), filepath.Dir(filepath.Join(builder, permissionsSourceRel))} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	src := string(mustRead(t, filepath.Join(callerDir, permissionsSourceRel)))
	templates := map[string]string{}
	entries, err := os.ReadDir(filepath.Join(callerDir, TemplatesDir, "agent"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if !e.IsDir() {
			templates[e.Name()] = string(mustRead(t, filepath.Join(callerDir, TemplatesDir, "agent", e.Name())))
		}
	}
	// The guard resolves its paths from the working directory, so every case runs
	// inside the sandbox: the repo is never the subject of a mutation.
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(builder); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := os.Chdir(old); err != nil {
			t.Errorf("restore cwd: %v", err)
		}
	}()
	reset := func() {
		for name, body := range templates {
			if err := os.WriteFile(filepath.Join(builder, TemplatesDir, "agent", name), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(builder, permissionsSourceRel), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write := func(p, body string) {
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	cases := []struct {
		name string
		want string
		mut  func()
	}{
		{"intact (control)", "", func() {}},
		{"(a) fragment deleted", "missing or unreadable", func() {
			if err := os.Remove(filepath.Join(builder, permissionsSourceRel)); err != nil {
				t.Fatal(err)
			}
		}},
		{"(b) fragment with trailing newline", "ends with a newline", func() {
			write(filepath.Join(builder, permissionsSourceRel), src+"\n")
		}},
		{"(c) rule added, count not bumped", "must hold exactly 29 rule maps", func() {
			write(filepath.Join(builder, permissionsSourceRel), src+"\n  - { action: websearch, resource: \"zz*\", effect: deny }")
		}},
		{"(d) fragment with two permissions keys", "define the 'permissions:' key exactly once", func() {
			write(filepath.Join(builder, permissionsSourceRel), src+"\npermissions:\n  - { action: websearch, resource: \"zz*\", effect: deny }")
		}},
		{"(e) directive dropped, old literal copy kept", "must include the shared permissions fragment exactly once", func() {
			write(filepath.Join(builder, TemplatesDir, "agent", "qa_architect.md"), strings.Replace(templates["qa_architect.md"], permissionsDirective, src, 1))
		}},
		{"(f) directive duplicated", "must include the shared permissions fragment exactly once", func() {
			write(filepath.Join(builder, TemplatesDir, "agent", "PE.md"), strings.Replace(templates["PE.md"], permissionsDirective, permissionsDirective+"\n# "+permissionsDirective, 1))
		}},
		{"(g) directive pointed at a dead path", "must include the shared permissions fragment exactly once", func() {
			write(filepath.Join(builder, TemplatesDir, "agent", "go_architect.md"), strings.Replace(templates["go_architect.md"], permissionsDirective, "{file:templates/permissions/technicall.yaml}", 1))
		}},
		{"(h) personal agent takes the shared block", "not a technical agent", func() {
			write(filepath.Join(builder, TemplatesDir, "agent", "finanzas.md"), strings.Replace(templates["finanzas.md"], "permissions:", permissionsDirective+"\npermissions:", 1))
		}},
	}

	for _, tc := range cases {
		reset()
		tc.mut()
		got := preflightPermissions()
		if tc.want == "" {
			if got != nil {
				t.Fatalf("%s: intact tree must pass, got %v", tc.name, got)
			}
			continue
		}
		if got == nil {
			t.Errorf("%s: build did NOT abort — silent drift is what this guard exists to kill", tc.name)
			continue
		}
		if !strings.Contains(got.Error(), tc.want) {
			t.Errorf("%s: reason lacks %q\ngot: %v", tc.name, tc.want, got)
		}
		if !strings.Contains(got.Error(), permissionsSourceRel) && !strings.Contains(got.Error(), filepath.Join(TemplatesDir, "agent")+"/") {
			t.Errorf("%s: reason names neither the fragment nor the template: %v", tc.name, got)
		}
	}
}

// TestPermissionsGolden pins the fragment bytes, so the A/B above cannot be
// satisfied by a fragment that quietly drifted from what was reviewed.
func TestPermissionsGolden(t *testing.T) {
	b := mustRead(t, filepath.Join(callerDir, permissionsSourceRel))
	if got := sha256.Sum256(b); hex.EncodeToString(got[:]) != goldenPermissionsSHA {
		t.Errorf("fragment sha=%s want=%s — a rule change is accepted by updating the constant, never by editing this test away", hex.EncodeToString(got[:]), goldenPermissionsSHA)
	}
	src := string(b)
	if strings.HasSuffix(src, "\n") {
		t.Error("fragment ends with a newline: contract violated on disk")
	}
	if n := strings.Count(src, permissionsMapMarker); n != permissionsMapCount {
		t.Errorf("fragment rule maps = %d, want %d", n, permissionsMapCount)
	}
}
