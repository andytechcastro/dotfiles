// Command hex_check validates Clean/Hexagonal architecture import rules for
// the Go module in the current directory. Dependencies must point inward:
//
//	API → Application → Domain ← Infrastructure
//
// Forbidden same-module edges (fatal):
//
//	domain         ✗→ application | infrastructure | api
//	application    ✗→ infrastructure | api
//	infrastructure ✗→ api
//
// api is the composition root and may import anything.
//
// Both naming vocabularies are recognized via path-segment aliases:
// domain|entity, application|usecase, infrastructure|adapter, api|handler.
//
// Designed to run file-mode from any project root (no module needed for the
// tool itself):
//
//	go run /absolute/path/to/hex_check.go
//
// Exit codes: 0 = clean (warnings allowed), 1 = violations, 2 = cannot analyze.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strings"
)

// Pkg is the subset of `go list -json` output consumed by this tool.
type Pkg struct {
	ImportPath string   `json:"ImportPath"`
	Imports    []string `json:"Imports"`
	Module     Module   `json:"Module"`
}

// Module mirrors the `Module` object in `go list -json` output. It is the
// single source of truth for module scoping: in workspace mode (go.work)
// `go list -m` prints every workspace module and would corrupt the prefix
// match, so the per-package Module info is used instead.
type Module struct {
	Path string `json:"Path"`
	Main bool   `json:"Main"`
}

// Layer is an architectural layer in the Clean Architecture model.
type Layer string

const (
	Domain         Layer = "domain"
	Application    Layer = "application"
	Infrastructure Layer = "infrastructure"
	API            Layer = "api"
)

// allLayers fixes iteration order so output and tests are deterministic.
var allLayers = []Layer{Domain, Application, Infrastructure, API}

// layerAliases are the path segments that mark a layer. Projects use either
// the Clean Architecture vocabulary or the Hexagonal one.
var layerAliases = map[Layer][]string{
	Domain:         {"domain", "entity"},
	Application:    {"application", "usecase"},
	Infrastructure: {"infrastructure", "adapter"},
	API:            {"api", "handler"},
}

// forbiddenTargets is the import matrix. API (composition root) is absent:
// unrestricted. Same-layer edges are never forbidden (enforced implicitly:
// no layer lists itself).
var forbiddenTargets = map[Layer][]Layer{
	Domain:         {Application, Infrastructure, API},
	Application:    {Infrastructure, API},
	Infrastructure: {API},
}

func (l Layer) rule() string {
	targets := forbiddenTargets[l]
	names := make([]string, 0, len(targets))
	for _, t := range targets {
		names = append(names, string(t))
	}
	return fmt.Sprintf("rule: %s must not import %s", l, strings.Join(names, " | "))
}

// Violation is a forbidden dependency edge between module-internal packages.
type Violation struct {
	Package string // offending importing package
	Import  string // offending imported package
	From    Layer
	To      Layer
}

func (v Violation) String() string {
	return fmt.Sprintf("❌ VIOLATION %s → %s: %s imports %s (%s)",
		v.From, v.To, v.Package, v.Import, v.From.rule())
}

// Warning flags a domain-layer package depending on a third-party package.
// Non-fatal: domain should be pure Go, but this does not break the dependency rule.
type Warning struct {
	Package string
	Import  string
}

func (w Warning) String() string {
	return fmt.Sprintf("⚠️  WARNING domain-purity: %s imports third-party %s (domain should depend only on stdlib and other domain packages)",
		w.Package, w.Import)
}

// layersOf returns every layer that any path segment of importPath marks.
// A package may legitimately match several aliases of the SAME layer
// (e.g. internal/domain/entity); it may also mix vocabularies across
// directories (e.g. .../usecase/.../entity/...), in which case the union of
// their forbidden targets applies.
func layersOf(importPath string) []Layer {
	segments := strings.Split(importPath, "/")
	var layers []Layer
	for _, layer := range allLayers {
		if slices.ContainsFunc(layerAliases[layer], func(alias string) bool {
			return slices.Contains(segments, alias)
		}) {
			layers = append(layers, layer)
		}
	}
	return layers
}

// inModule reports whether importPath belongs to the analyzed module.
// This scoping kills false positives such as external k8s.io/api/core/v1.
func inModule(importPath, modulePath string) bool {
	return importPath == modulePath || strings.HasPrefix(importPath, modulePath+"/")
}

// isStdlib is a heuristic: stdlib import paths have no dot in the first
// segment (net/http, fmt); module-scoped paths are handled by the caller.
func isStdlib(importPath string) bool {
	first, _, _ := strings.Cut(importPath, "/")
	return !strings.Contains(first, ".")
}

// check is the pure rule engine, decoupled from `go list` so it is testable.
func check(pkgs []Pkg, modulePath string) (violations []Violation, warnings []Warning) {
	seenV := make(map[Violation]bool)
	seenW := make(map[Warning]bool)

	for _, p := range pkgs {
		if !inModule(p.ImportPath, modulePath) {
			continue
		}
		srcLayers := layersOf(p.ImportPath)
		if len(srcLayers) == 0 {
			continue
		}
		for _, imp := range p.Imports {
			if inModule(imp, modulePath) {
				dstLayers := layersOf(imp)
				for _, from := range srcLayers {
					for _, to := range dstLayers {
						if !slices.Contains(forbiddenTargets[from], to) {
							continue
						}
						v := Violation{Package: p.ImportPath, Import: imp, From: from, To: to}
						if !seenV[v] {
							seenV[v] = true
							violations = append(violations, v)
						}
					}
				}
				continue
			}
			if !isStdlib(imp) && slices.Contains(srcLayers, Domain) {
				w := Warning{Package: p.ImportPath, Import: imp}
				if !seenW[w] {
					seenW[w] = true
					warnings = append(warnings, w)
				}
			}
		}
	}

	sort.SliceStable(violations, func(i, j int) bool {
		if violations[i].Package != violations[j].Package {
			return violations[i].Package < violations[j].Package
		}
		return violations[i].Import < violations[j].Import
	})
	sort.SliceStable(warnings, func(i, j int) bool {
		if warnings[i].Package != warnings[j].Package {
			return warnings[i].Package < warnings[j].Package
		}
		return warnings[i].Import < warnings[j].Import
	})
	return violations, warnings
}

// parsePackages decodes the stream of JSON objects emitted by `go list -json ./...`.
func parsePackages(r io.Reader) ([]Pkg, error) {
	var pkgs []Pkg
	dec := json.NewDecoder(r)
	for dec.More() {
		var p Pkg
		if err := dec.Decode(&p); err != nil {
			return nil, fmt.Errorf("decoding `go list -json` output: %w", err)
		}
		pkgs = append(pkgs, p)
	}
	return pkgs, nil
}

func main() {
	pkgs, modulePath, err := load(".")
	if err != nil {
		fmt.Fprintf(os.Stderr, "hex_check: %v\n", err)
		os.Exit(2)
	}

	violations, warnings := check(pkgs, modulePath)

	for _, w := range warnings {
		fmt.Println(w)
	}
	for _, v := range violations {
		fmt.Println(v)
	}

	if len(violations) > 0 {
		fmt.Printf("\n❌ %d violation(s), %d warning(s). Dependencies must flow inward: API → Application → Domain ← Infrastructure\n",
			len(violations), len(warnings))
		os.Exit(1)
	}
	if len(warnings) > 0 {
		fmt.Printf("\n✅ No violations. %d warning(s) above (domain purity recommended).\n", len(warnings))
		return
	}
	fmt.Println("✅ Hexagonal architecture is clean!")
}

// load runs `go list -json ./...` in dir ("" = cwd) and returns its packages
// plus the module path they belong to. Module scoping comes from the
// per-package Module object — NOT `go list -m`, which in workspace mode
// (go.work) prints one line per workspace module and corrupts the prefix
// match, producing a silent false-clean. Run from a module root; a workspace
// root listing packages from several modules analyzes only the first one.
func load(dir string) ([]Pkg, string, error) {
	out, err := runGo(dir, "list", "-json", "./...")
	if err != nil {
		return nil, "", fmt.Errorf("listing packages (`go list -json ./...` — run from a Go module root): %w", err)
	}
	pkgs, err := parsePackages(bytes.NewReader(out))
	if err != nil {
		return nil, "", err
	}
	modulePath := modulePathOf(pkgs)
	if modulePath == "" {
		return nil, "", errors.New("not a Go module root (run from a directory containing go.mod)")
	}
	return pkgs, modulePath, nil
}

// modulePathOf prefers the first package from a Main module, falling back to
// any package carrying Module info.
func modulePathOf(pkgs []Pkg) string {
	fallback := ""
	for _, p := range pkgs {
		if p.Module.Path == "" {
			continue
		}
		if p.Module.Main {
			return p.Module.Path
		}
		if fallback == "" {
			fallback = p.Module.Path
		}
	}
	return fallback
}

func runGo(dir string, args ...string) ([]byte, error) {
	cmd := exec.Command("go", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return nil, fmt.Errorf("%w: %s", err, msg)
		}
		return nil, err
	}
	return stdout.Bytes(), nil
}
