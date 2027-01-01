// Package archfitness checks the layer rules on the real import graph.
//
// The rules live in one table (layerRules). The graph comes from
// golang.org/x/tools/go/packages, so a rule sees what the compiler sees: an
// alias import, a renamed file or a moved function cannot hide an edge.
//
// knownViolations is a ratchet. It lists each edge that breaks a rule today,
// with the issue that removes it. The test fails on a new violation, and it
// also fails when a listed edge is gone, so the list can only shrink.
package archfitness

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"golang.org/x/tools/go/packages"
)

const module = "roboticus"

// layerRule forbids a set of imports for every package under From.
// Paths are module-relative ("internal/db"); a path also covers its
// sub-packages. Std paths ("net/http") are written as they are.
type layerRule struct {
	From string
	// Forbid lists direct imports that From must not have.
	Forbid []string
	// OnlyInternal, when set, is the complete list of internal/ packages
	// that From may import directly. Every other internal/ import breaks it.
	OnlyInternal []string
	// ForbidTransitive lists packages that must not be in From's
	// transitive dependency cone at all.
	ForbidTransitive []string
	Reason           string
}

var layerRules = []layerRule{
	{
		From:   "internal/core",
		Forbid: []string{"internal/api", "internal/pipeline", "internal/agent", "internal/llm"},
		// core is imported by db and most of the tree; net/http here drags the
		// HTTP stack into every cone. Use internal/httpx, oauth or themestate.
		ForbidTransitive: []string{
			"net/http",
			"internal/hostresources/sampler",
			"github.com/shirou/gopsutil",
		},
		Reason: "core is the lowest layer",
	},
	{
		From: "internal/db",
		Forbid: []string{
			"internal/api", "internal/pipeline", "internal/agent", "internal/agency", "internal/llm",
			// Domain packages whose types db would have to interpret. The store owns its row
			// types, and an adapter subpackage (approvaldb, maildb) maps them to the domain.
			// A pure value type that db stores as opaque JSON, such as modelstate.Snapshot,
			// is not banned: db never reads inside it.
			"internal/approvalstate", "internal/mail",
		},
		ForbidTransitive: []string{
			"net/http",
			"internal/hostresources/sampler",
			"github.com/shirou/gopsutil",
		},
		Reason: "db is the persistence layer and imports no domain or higher layer",
	},
	{
		From:   "internal/llm",
		Forbid: []string{"internal/pipeline", "internal/api", "internal/db", "internal/update"},
		Reason: "llm is the model gateway; it persists through interfaces it owns, wired by the daemon",
	},
	{
		From:   "internal/pipeline",
		Forbid: []string{"internal/api"},
		Reason: "pipeline must not depend on the API layer",
	},
	{
		From:   "internal/schedule",
		Forbid: []string{"internal/api"},
		Reason: "schedule must not depend on the API layer",
	},
	{
		From:   "internal/agent",
		Forbid: []string{"internal/api"},
		Reason: "agent must not depend on the API layer or route handlers",
	},
	{
		From:   "internal/api/routes",
		Forbid: []string{"internal/agent"},
		Reason: "route handlers reach business logic through pipeline, not agent",
	},
	{
		From:   "internal/channel",
		Forbid: []string{"internal/pipeline", "internal/agent"},
		Reason: "channel adapters carry messages; they do not run the pipeline or the agent",
	},
	{
		From:   "internal/security",
		Forbid: []string{"internal/api", "internal/agent"},
		Reason: "security must not depend on API or agent layers",
	},
	{
		From:   "internal/wallet",
		Forbid: []string{"internal/api"},
		Reason: "wallet must not depend on the API layer",
	},
	{
		From:         "internal/testutil",
		OnlyInternal: []string{"internal/db", "internal/core", "internal/llm"},
		Reason:       "internal/testutil stays a thin fixture layer",
	},
}

// knownViolations maps "from -> to" (module-relative package paths) to the
// issue that removes the edge. Remove an entry in the same change that
// removes the import. Never add one: fix the import instead.
var knownViolations = map[string]string{
	"internal/llm -> internal/db": "KOP-453",
}

type importGraph struct {
	// direct maps a package path to its direct imports (non-test files).
	direct map[string][]string
}

var (
	graphOnce sync.Once
	graph     importGraph
	graphErr  error
)

func repoRoot() string { return filepath.Clean(filepath.Join("..", "..")) }

func loadGraph(t *testing.T) importGraph {
	t.Helper()
	graphOnce.Do(func() {
		cfg := &packages.Config{
			Mode: packages.NeedName | packages.NeedImports | packages.NeedDeps,
			Dir:  repoRoot(),
		}
		pkgs, err := packages.Load(cfg, module+"/...")
		if err != nil {
			graphErr = err
			return
		}
		g := importGraph{direct: map[string][]string{}}
		var loadErrs []string
		packages.Visit(pkgs, nil, func(p *packages.Package) {
			for _, e := range p.Errors {
				loadErrs = append(loadErrs, e.Error())
			}
			for imp := range p.Imports {
				g.direct[p.PkgPath] = append(g.direct[p.PkgPath], imp)
			}
			if _, ok := g.direct[p.PkgPath]; !ok {
				g.direct[p.PkgPath] = nil
			}
		})
		if len(loadErrs) > 0 {
			graphErr = fmt.Errorf("package load errors:\n%s", strings.Join(loadErrs, "\n"))
			return
		}
		graph = g
		graphErr = recordSourceInputs(repoRoot())
	})
	if graphErr != nil {
		t.Fatal(graphErr)
	}
	return graph
}

// recordSourceInputs stats every Go source and directory in the module.
// packages.Load reads the tree in a `go list` subprocess, which the go test
// cache does not see, so without this a cached PASS survives an edit that adds
// a forbidden import. The test binary's own Stat and ReadDir calls are logged
// and become part of the cache key.
func recordSourceInputs(root string) error {
	return filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != root && (strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules" || d.Name() == "testdata") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(path, ".go") || d.Name() == "go.mod" || d.Name() == "go.sum" {
			_, err = os.Stat(path)
		}
		return err
	})
}

// abs turns a module-relative rule path into an import path. Std paths have
// no "internal/" root and pass through.
func abs(p string) string {
	if strings.HasPrefix(p, "internal/") {
		return module + "/" + p
	}
	return p
}

func rel(p string) string { return strings.TrimPrefix(p, module+"/") }

func under(pkg, root string) bool { return pkg == root || strings.HasPrefix(pkg, root+"/") }

func (g importGraph) cone(pkg string) map[string]bool {
	seen := map[string]bool{}
	stack := []string{pkg}
	for len(stack) > 0 {
		p := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, imp := range g.direct[p] {
			if !seen[imp] {
				seen[imp] = true
				stack = append(stack, imp)
			}
		}
	}
	return seen
}

// violations returns every "from -> to" edge that breaks a rule, with the
// rule's reason. Transitive edges are written "from ->> to".
func (g importGraph) violations(rules []layerRule) map[string]string {
	out := map[string]string{}
	for _, r := range rules {
		root := abs(r.From)
		for pkg, imports := range g.direct {
			if !under(pkg, root) {
				continue
			}
			for _, imp := range imports {
				for _, f := range r.Forbid {
					if under(imp, abs(f)) {
						out[rel(pkg)+" -> "+rel(imp)] = r.Reason
					}
				}
				if r.OnlyInternal != nil && under(imp, module+"/internal") && !allowedIn(imp, r.OnlyInternal) {
					out[rel(pkg)+" -> "+rel(imp)] = r.Reason
				}
			}
			if len(r.ForbidTransitive) > 0 {
				c := g.cone(pkg)
				for _, f := range r.ForbidTransitive {
					target := abs(f)
					for imp := range c {
						if under(imp, target) {
							out[rel(pkg)+" ->> "+f] = r.Reason
							break
						}
					}
				}
			}
		}
	}
	return out
}

func allowedIn(imp string, allowed []string) bool {
	for _, a := range allowed {
		if imp == abs(a) {
			return true
		}
	}
	return false
}

// diff compares the found violations with the allowlist. It returns the new
// violations (not listed) and the stale entries (listed but gone).
func diff(found, known map[string]string) (added, stale []string) {
	for edge, reason := range found {
		if _, ok := known[edge]; !ok {
			added = append(added, edge+"  ("+reason+")")
		}
	}
	for edge, issue := range known {
		if _, ok := found[edge]; !ok {
			stale = append(stale, edge+"  ("+issue+")")
		}
	}
	sort.Strings(added)
	sort.Strings(stale)
	return added, stale
}

func TestImportGraph_LayerRules(t *testing.T) {
	g := loadGraph(t)
	added, stale := diff(g.violations(layerRules), knownViolations)
	for _, e := range added {
		t.Errorf("new layer violation: %s — remove the import; do not add it to knownViolations", e)
	}
	for _, e := range stale {
		t.Errorf("knownViolations entry no longer exists: %s — delete it so the ratchet holds", e)
	}
}

// TestImportGraph_RulesMatchRealPackages fails when a rule names a package
// that does not exist. A rule on a renamed package would pass forever.
func TestImportGraph_RulesMatchRealPackages(t *testing.T) {
	g := loadGraph(t)
	exists := func(p string) bool {
		for pkg := range g.direct {
			if under(pkg, abs(p)) {
				return true
			}
		}
		return false
	}
	for _, r := range layerRules {
		for _, p := range append(append(append([]string{r.From}, r.Forbid...), r.OnlyInternal...), r.ForbidTransitive...) {
			if !exists(p) {
				t.Errorf("rule for %s names %s, which is not in the import graph", r.From, p)
			}
		}
	}
	for edge := range knownViolations {
		parts := strings.Split(edge, " -> ")
		if len(parts) != 2 || !exists(parts[0]) || !exists(parts[1]) {
			t.Errorf("knownViolations key %q does not name two real packages", edge)
		}
	}
}

// TestImportGraph_RatchetDetects proves the check can fail. It runs the real
// rule logic on a small graph with one new bad edge and one stale entry.
func TestImportGraph_RatchetDetects(t *testing.T) {
	g := importGraph{direct: map[string][]string{
		"roboticus/internal/db":                     {"roboticus/internal/core", "roboticus/internal/llm"},
		"roboticus/internal/core":                   {"roboticus/internal/redact"},
		"roboticus/internal/redact":                 {"net/http", "github.com/shirou/gopsutil/v4/process"},
		"roboticus/internal/testutil":                        {"roboticus/internal/pipeline"},
		"roboticus/internal/pipeline":               nil,
		"roboticus/internal/llm":                    nil,
		"net/http":                              nil,
		"github.com/shirou/gopsutil/v4/process": nil,
	}}
	known := map[string]string{"internal/db -> internal/mail": "KOP-0"}
	added, stale := diff(g.violations(layerRules), known)
	want := []string{
		"internal/core ->> github.com/shirou/gopsutil",
		"internal/core ->> net/http",
		"internal/db ->> github.com/shirou/gopsutil",
		"internal/db ->> net/http",
		"internal/db -> internal/llm",
		"internal/testutil -> internal/pipeline",
	}
	if len(added) != len(want) {
		t.Fatalf("added = %v, want %d entries for %v", added, len(want), want)
	}
	for _, w := range want {
		found := false
		for _, a := range added {
			if strings.HasPrefix(a, w+"  (") {
				found = true
			}
		}
		if !found {
			t.Errorf("missing violation %q in %v", w, added)
		}
	}
	if len(stale) != 1 || !strings.HasPrefix(stale[0], "internal/db -> internal/mail") {
		t.Errorf("stale = %v, want the unused allowlist entry", stale)
	}
}

func TestMain(m *testing.M) {
	if _, err := os.Stat(filepath.Join(repoRoot(), "go.mod")); err != nil {
		fmt.Fprintln(os.Stderr, "archfitness: repo root not found:", err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}
