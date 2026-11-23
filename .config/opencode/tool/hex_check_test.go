package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func pk(ip string, imports ...string) Pkg {
	return Pkg{ImportPath: ip, Imports: imports}
}

const mod = "example.com/m"

func TestCheck(t *testing.T) {
	tests := []struct {
		name          string
		pkgs          []Pkg
		wantViol      []Violation // exact violations expected (order-normalized by sort)
		wantWarnCount int
	}{
		// --- all 6 forbidden edges, Clean Architecture vocabulary ---
		{
			name:     "domain -> application",
			pkgs:     []Pkg{pk(mod+"/internal/domain/user", mod+"/internal/application/usecase")},
			wantViol: []Violation{{Package: mod + "/internal/domain/user", Import: mod + "/internal/application/usecase", From: Domain, To: Application}},
		},
		{
			name:     "domain -> infrastructure",
			pkgs:     []Pkg{pk(mod+"/internal/domain/user", mod+"/internal/infrastructure/db")},
			wantViol: []Violation{{Package: mod + "/internal/domain/user", Import: mod + "/internal/infrastructure/db", From: Domain, To: Infrastructure}},
		},
		{
			name:     "domain -> api",
			pkgs:     []Pkg{pk(mod+"/internal/domain/user", mod+"/internal/api/http")},
			wantViol: []Violation{{Package: mod + "/internal/domain/user", Import: mod + "/internal/api/http", From: Domain, To: API}},
		},
		{
			name:     "application -> infrastructure",
			pkgs:     []Pkg{pk(mod+"/internal/application/usecase", mod+"/internal/infrastructure/db")},
			wantViol: []Violation{{Package: mod + "/internal/application/usecase", Import: mod + "/internal/infrastructure/db", From: Application, To: Infrastructure}},
		},
		{
			name:     "application -> api",
			pkgs:     []Pkg{pk(mod+"/internal/application/usecase", mod+"/internal/api/http")},
			wantViol: []Violation{{Package: mod + "/internal/application/usecase", Import: mod + "/internal/api/http", From: Application, To: API}},
		},
		{
			name:     "infrastructure -> api",
			pkgs:     []Pkg{pk(mod+"/internal/infrastructure/db", mod+"/internal/api/http")},
			wantViol: []Violation{{Package: mod + "/internal/infrastructure/db", Import: mod + "/internal/api/http", From: Infrastructure, To: API}},
		},

		// --- alternate Hexagonal vocabulary: usecase/handler/adapter/entity ---
		{
			name:     "entity -> usecase",
			pkgs:     []Pkg{pk(mod+"/internal/entity/order", mod+"/internal/usecase/create")},
			wantViol: []Violation{{Package: mod + "/internal/entity/order", Import: mod + "/internal/usecase/create", From: Domain, To: Application}},
		},
		{
			name:     "usecase -> adapter",
			pkgs:     []Pkg{pk(mod+"/internal/usecase/create", mod+"/internal/adapter/postgres")},
			wantViol: []Violation{{Package: mod + "/internal/usecase/create", Import: mod + "/internal/adapter/postgres", From: Application, To: Infrastructure}},
		},
		{
			name:     "usecase -> handler",
			pkgs:     []Pkg{pk(mod+"/internal/usecase/create", mod+"/internal/handler/rest")},
			wantViol: []Violation{{Package: mod + "/internal/usecase/create", Import: mod + "/internal/handler/rest", From: Application, To: API}},
		},
		{
			name:     "adapter -> handler",
			pkgs:     []Pkg{pk(mod+"/internal/adapter/postgres", mod+"/internal/handler/rest")},
			wantViol: []Violation{{Package: mod + "/internal/adapter/postgres", Import: mod + "/internal/handler/rest", From: Infrastructure, To: API}},
		},
		{
			name:     "entity -> adapter",
			pkgs:     []Pkg{pk(mod+"/internal/entity/order", mod+"/internal/adapter/postgres")},
			wantViol: []Violation{{Package: mod + "/internal/entity/order", Import: mod + "/internal/adapter/postgres", From: Domain, To: Infrastructure}},
		},
		{
			name:     "entity -> handler",
			pkgs:     []Pkg{pk(mod+"/internal/entity/order", mod+"/internal/handler/rest")},
			wantViol: []Violation{{Package: mod + "/internal/entity/order", Import: mod + "/internal/handler/rest", From: Domain, To: API}},
		},

		// --- legal edges ---
		{
			name: "application -> domain is inward and legal",
			pkgs: []Pkg{pk(mod+"/internal/application/usecase", mod+"/internal/domain/user")},
		},
		{
			name: "infrastructure -> domain is legal",
			pkgs: []Pkg{pk(mod+"/internal/infrastructure/db", mod+"/internal/domain/user")},
		},
		{
			name: "api is composition root: may import anything",
			pkgs: []Pkg{pk(mod+"/internal/api/http",
				mod+"/internal/application/usecase",
				mod+"/internal/domain/user",
				mod+"/internal/infrastructure/db")},
		},
		{
			name: "same-layer domain -> domain not flagged",
			pkgs: []Pkg{pk(mod+"/internal/domain/user", mod+"/internal/domain/valueobject")},
		},
		{
			name: "same-layer usecase -> usecase not flagged",
			pkgs: []Pkg{pk(mod+"/internal/usecase/create", mod+"/internal/usecase/list")},
		},
		{
			name: "multi-alias same layer: domain/entity -> entity matches domain only",
			pkgs: []Pkg{pk(mod+"/internal/domain/entity/user", mod+"/internal/entity/address")},
		},
		{
			name: "mixed vocabulary in one path: union of forbidden targets applies",
			pkgs: []Pkg{pk(mod+"/internal/domain/usecase/helper", mod+"/internal/adapter/db")},
			// path marks BOTH domain and application → importing infrastructure
			// violates two rules (sorted by From order? sort is by pkg/import,
			// equal keys keep append order: Domain first, then Application)
			wantViol: []Violation{
				{Package: mod + "/internal/domain/usecase/helper", Import: mod + "/internal/adapter/db", From: Domain, To: Infrastructure},
				{Package: mod + "/internal/domain/usecase/helper", Import: mod + "/internal/adapter/db", From: Application, To: Infrastructure},
			},
		},
		{
			name: "non-layer packages ignored",
			pkgs: []Pkg{pk(mod+"/internal/pkg/util", mod+"/internal/config")},
		},
		{
			name: "stdlib imports ignored",
			pkgs: []Pkg{pk(mod+"/internal/domain/user", "fmt", "net/http", "context")},
		},

		// --- module scoping kills external false positives ---
		{
			name: "external k8s.io/api/core/v1 not flagged as api layer",
			pkgs: []Pkg{pk(mod+"/internal/infrastructure/db", "k8s.io/api/core/v1")},
			// infrastructure pkg importing third-party: no violation, no domain warning
		},
		{
			name: "external */handler/* not flagged",
			pkgs: []Pkg{pk(mod+"/internal/application/usecase", "github.com/gin-gonic/handler")},
		},
		{
			name: "own module path equals prefix without slash: not layer-scoped",
			pkgs: []Pkg{pk("example.com/other/api/routes", "example.com/other/handler/x")},
			// different module entirely: out of scope, must be ignored
		},

		// --- domain purity warnings ---
		{
			name:          "domain importing third-party is a warning, not a violation",
			pkgs:          []Pkg{pk(mod+"/internal/domain/user", "github.com/stretchr/testify/assert")},
			wantWarnCount: 1,
		},
		{
			name:          "entity alias also triggers purity warning",
			pkgs:          []Pkg{pk(mod+"/internal/entity/order", "go.uber.org/zap")},
			wantWarnCount: 1,
		},
		{
			name: "duplicate imports deduplicated in violations",
			pkgs: []Pkg{
				pk(mod+"/internal/domain/user", mod+"/internal/application/usecase"),
				pk(mod+"/internal/domain/user", mod+"/internal/application/usecase"),
			},
			wantViol: []Violation{{Package: mod + "/internal/domain/user", Import: mod + "/internal/application/usecase", From: Domain, To: Application}},
		},
		{
			name:     "warning deduplicated",
			pkgs:     []Pkg{pk(mod+"/internal/domain/user", "github.com/x/y"), pk(mod+"/internal/domain/user", "github.com/x/y")},
			wantViol: nil,

			wantWarnCount: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			violations, warnings := check(tt.pkgs, mod)

			if len(violations) != len(tt.wantViol) {
				t.Fatalf("got %d violations, want %d:\n%s", len(violations), len(tt.wantViol), renderViolations(violations))
			}
			for i, want := range tt.wantViol {
				got := violations[i]
				if got != want {
					t.Errorf("violation[%d] = %+v, want %+v", i, got, want)
				}
			}
			if len(warnings) != tt.wantWarnCount {
				t.Errorf("got %d warnings, want %d: %v", len(warnings), tt.wantWarnCount, warnings)
			}
		})
	}
}

func renderViolations(vs []Violation) string {
	var b strings.Builder
	for _, v := range vs {
		b.WriteString("  " + v.String() + "\n")
	}
	return b.String()
}

func TestLayersOf(t *testing.T) {
	tests := []struct {
		path string
		want []Layer
	}{
		{mod + "/internal/domain/user", []Layer{Domain}},
		{mod + "/internal/entity/order", []Layer{Domain}},
		{mod + "/internal/domain/entity/user", []Layer{Domain}},
		{mod + "/internal/application/usecase", []Layer{Application}},
		{mod + "/internal/usecase/create", []Layer{Application}},
		{mod + "/internal/infrastructure/db", []Layer{Infrastructure}},
		{mod + "/internal/adapter/pg", []Layer{Infrastructure}},
		{mod + "/internal/api/http", []Layer{API}},
		{mod + "/internal/handler/rest", []Layer{API}},
		{mod + "/internal/config", nil},
		{"k8s.io/api/core/v1", []Layer{API}}, // layersOf is path-agnostic; scoping happens in check
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			got := layersOf(tt.path)
			if len(got) != len(tt.want) {
				t.Fatalf("layersOf(%q) = %v, want %v", tt.path, got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Errorf("layersOf(%q)[%d] = %v, want %v", tt.path, i, got, tt.want)
				}
			}
		})
	}
}

func TestIsStdlib(t *testing.T) {
	tests := []struct {
		path string
		want bool
	}{
		{"fmt", true},
		{"net/http", true},
		{"go.uber.org/zap", false},
		{"github.com/x/y", false},
		{"k8s.io/api/core/v1", false},
		{"example.com/m/internal/domain/x", false},
	}
	for _, tt := range tests {
		if got := isStdlib(tt.path); got != tt.want {
			t.Errorf("isStdlib(%q) = %v, want %v", tt.path, got, tt.want)
		}
	}
}

func TestParsePackages(t *testing.T) {
	// `go list -json ./...` emits a stream of objects, not an array.
	raw := `{"ImportPath": "a/b", "Imports": ["fmt"], "Module": {"Path": "m1", "Main": true}}{"ImportPath": "c/d", "Imports": [], "Module": {"Path": "m2", "Main": false}}{"ImportPath": "e", "Imports": []}`
	pkgs, err := parsePackages(strings.NewReader(raw))
	if err != nil {
		t.Fatalf("parsePackages: %v", err)
	}
	if len(pkgs) != 3 {
		t.Fatalf("got %d packages, want 3", len(pkgs))
	}
	if pkgs[0].ImportPath != "a/b" || len(pkgs[0].Imports) != 1 {
		t.Errorf("pkg[0] = %+v", pkgs[0])
	}
	if pkgs[0].Module.Path != "m1" || !pkgs[0].Module.Main {
		t.Errorf("pkg[0].Module = %+v, want {m1 true}", pkgs[0].Module)
	}
	if pkgs[1].Module.Path != "m2" || pkgs[1].Module.Main {
		t.Errorf("pkg[1].Module = %+v, want {m2 false}", pkgs[1].Module)
	}
	if pkgs[2].Module.Path != "" {
		t.Errorf("pkg[2].Module = %+v, want zero Module", pkgs[2].Module)
	}
}

func TestModulePathOf(t *testing.T) {
	withMod := func(ip, mp string, main bool) Pkg {
		p := pk(ip)
		p.Module = Module{Path: mp, Main: main}
		return p
	}
	tests := []struct {
		name string
		pkgs []Pkg
		want string
	}{
		{"main preferred over earlier non-main", []Pkg{withMod("b/x", "b", false), withMod("a/x", "a", true)}, "a"},
		{"first main wins among several", []Pkg{withMod("a/x", "a", true), withMod("b/x", "b", true)}, "a"},
		{"fallback to any module when no main", []Pkg{withMod("a/x", "a", false), withMod("b/x", "b", false)}, "a"},
		{"no module info", []Pkg{pk("a/x"), pk("b")}, ""},
		{"empty pkg list", nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := modulePathOf(tt.pkgs); got != tt.want {
				t.Errorf("modulePathOf = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestFixtureModule runs the analyzer (load + check) against the fixture
// module under testdata/, which contains exactly the 6 forbidden edges plus
// a set of legal ones.
func TestFixtureModule(t *testing.T) {
	dir := fixtureDir(t)

	pkgs, modulePath, err := load(dir)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if modulePath != "hexfixture" {
		t.Fatalf("module path = %q, want %q", modulePath, "hexfixture")
	}
	if len(pkgs) == 0 {
		t.Fatal("fixture has no packages")
	}

	violations, warnings := check(pkgs, modulePath)
	if len(warnings) != 0 {
		t.Errorf("unexpected warnings: %v", warnings)
	}
	assertSixEdges(t, violations)
}

// TestFixtureWorkspace is the WORKSPACE-MODE REGRESSION TEST: with a go.work
// listing multiple modules, `go list -m` prints one line per module, so the
// old modulePath derivation matched NOTHING and reported a silent false-clean.
// The checker must still find all 6 violations from inside a member module.
func TestFixtureWorkspace(t *testing.T) {
	dir := fixtureDir(t)

	ws := t.TempDir()
	member := filepath.Join(ws, "hexfixture")
	if err := os.CopyFS(member, os.DirFS(dir)); err != nil {
		t.Fatalf("copy fixture into workspace: %v", err)
	}
	// Second module so the workspace is genuinely multi-module (the bug
	// condition; a single-member workspace would keep the old code limping).
	other := filepath.Join(ws, "other")
	if err := os.MkdirAll(filepath.Join(other, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(other, "go.mod"), "module other\n\ngo 1.24\n")
	writeFile(t, filepath.Join(other, "pkg", "pkg.go"), "package pkg\n")
	writeFile(t, filepath.Join(ws, "go.work"), "go 1.24\n\nuse (\n\t./hexfixture\n\t./other\n)\n")

	pkgs, modulePath, err := load(member)
	if err != nil {
		t.Fatalf("load in workspace member: %v", err)
	}
	if modulePath != "hexfixture" {
		t.Fatalf("workspace module path = %q, want %q (multi-line `go list -m` contamination?)", modulePath, "hexfixture")
	}
	// `./...` from inside a member must scope to that member only.
	for _, p := range pkgs {
		if !strings.HasPrefix(p.ImportPath, "hexfixture/") {
			t.Fatalf("foreign package leaked into workspace member analysis: %s", p.ImportPath)
		}
	}

	violations, warnings := check(pkgs, modulePath)
	if len(warnings) != 0 {
		t.Errorf("unexpected warnings: %v", warnings)
	}
	assertSixEdges(t, violations)
}

func fixtureDir(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skipf("go binary unavailable: %v", err)
	}
	dir := filepath.Join("testdata", "hexfixture")
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err != nil {
		t.Skipf("fixture missing: %v", err)
	}
	// Probe go list in the fixture env; skip gracefully when unusable.
	if _, err := runGo(dir, "list", "-m"); err != nil {
		t.Skipf("go list unavailable in fixture env: %v", err)
	}
	return dir
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func assertSixEdges(t *testing.T, violations []Violation) {
	t.Helper()
	wantEdges := map[[2]Layer]int{
		{Domain, Application}:         1,
		{Domain, Infrastructure}:      1,
		{Domain, API}:                 1,
		{Application, Infrastructure}: 1,
		{Application, API}:            1,
		{Infrastructure, API}:         1,
	}
	if len(violations) != len(wantEdges) {
		t.Fatalf("got %d violations, want %d:\n%s", len(violations), len(wantEdges), renderViolations(violations))
	}
	gotEdges := make(map[[2]Layer]int)
	for _, v := range violations {
		gotEdges[[2]Layer{v.From, v.To}]++
		if !inModule(v.Package, "hexfixture") || !inModule(v.Import, "hexfixture") {
			t.Errorf("out-of-scope violation: %v", v)
		}
	}
	for edge, want := range wantEdges {
		if gotEdges[edge] != want {
			t.Errorf("edge %v → %v: got %d, want %d", edge[0], edge[1], gotEdges[edge], want)
		}
	}
}
