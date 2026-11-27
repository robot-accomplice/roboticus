// Read-model fitness check. The *state and *view packages are the read
// models that the API serves. A read model that returns map[string]any hides
// its shape from the compiler: a renamed or dropped key breaks the API and
// the dashboard, and no caller fails to build. This check keeps the return
// types typed (KOP-445).
package archfitness

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"regexp"
	"sort"
	"strings"
	"testing"

	"golang.org/x/tools/go/packages"
)

// readModelPkg matches an internal read-model package: internal/<name>state
// or internal/<name>view, and the sub-packages under it.
var readModelPkg = regexp.MustCompile(`^` + module + `/internal/[a-z]+(state|view)(/|$)`)

// knownUntypedReadModels is a ratchet. It lists each exported read-model
// function ("pkg.Func" or "pkg.Type.Method", module-relative) that still
// returns map[string]any, with the reason it stays a map. The test fails on a
// new entry and on a stale one, so the list can only shrink.
var knownUntypedReadModels = map[string]string{
	// Each package converts in its own KOP-445 group PR (one PR per package
	// group, each builds and tests alone). Converting all 23 packages in one
	// change would collide with the clusters editing pipeline and api.
	"internal/agentstate.BuildRegistryView":             "KOP-445: package group not converted yet",
	"internal/agentstate.BuildSubagentRegistryView":     "KOP-445: package group not converted yet",
	"internal/agentstate.BuildSubagentRosterCards":      "KOP-445: package group not converted yet",
	"internal/agentstate.ReadRoster":                    "KOP-445: package group not converted yet",
	"internal/agentstate.ReadSubagents":                 "KOP-445: package group not converted yet",
	"internal/approvalstate.ReadApprovals":              "KOP-445: package group not converted yet",
	"internal/breakerview.ReadRoutingBreakers":          "KOP-445: package group not converted yet",
	"internal/breakerview.ReadStatus":                   "KOP-445: package group not converted yet",
	"internal/catalogstate.ReadSkillsCatalog":           "KOP-445: package group not converted yet",
	"internal/channelstate.ReplayDeadLetter":            "KOP-445: package group not converted yet",
	"internal/comparisonview.ReadComparison":            "KOP-445: package group not converted yet",
	"internal/configstate.BuildSchema":                  "KOP-445: package group not converted yet",
	"internal/configstate.KeystoreUnlockResult":         "KOP-445: package group not converted yet",
	"internal/configstate.ReadCapabilities":             "KOP-445: package group not converted yet",
	"internal/configstate.ReadConfigView":               "KOP-445: package group not converted yet",
	"internal/configstate.ReadKeystoreStatus":           "KOP-445: package group not converted yet",
	"internal/cronstate.AuditUndeliverablePushJobs":     "KOP-445: package group not converted yet",
	"internal/cronstate.CreateJob":                      "KOP-445: package group not converted yet",
	"internal/cronstate.QueueJobNow":                    "KOP-445: package group not converted yet",
	"internal/cronstate.ReadJobs":                       "KOP-445: package group not converted yet",
	"internal/cronstate.ReadJobsStrict":                 "KOP-445: package group not converted yet",
	"internal/cronstate.ReadRuns":                       "KOP-445: package group not converted yet",
	"internal/cronstate.ReadRunsStrict":                 "KOP-445: package group not converted yet",
	"internal/cronstate.RecoverJobs":                    "KOP-445: package group not converted yet",
	"internal/cronstate.RepairJobDelivery":              "KOP-445: package group not converted yet",
	"internal/cronstate.ScanJob":                        "KOP-445: package group not converted yet",
	"internal/localruntimeview.ReadLocalRuntime":        "KOP-445: package group not converted yet",
	"internal/mcpstate.ReadCatalog":                     "KOP-445: package group not converted yet",
	"internal/mcpstate.ReadRuntime":                     "KOP-445: package group not converted yet",
	"internal/mcpstate.ReadServers":                     "KOP-445: package group not converted yet",
	"internal/mcpstate.RefreshTools":                    "KOP-445: package group not converted yet",
	"internal/mcpstate.TestServer":                      "KOP-445: package group not converted yet",
	"internal/memorystate.Analytics":                    "KOP-445: package group not converted yet",
	"internal/memorystate.Categories":                   "KOP-445: package group not converted yet",
	"internal/memorystate.ReadEpisodic":                 "KOP-445: package group not converted yet",
	"internal/memorystate.ReadSemantic":                 "KOP-445: package group not converted yet",
	"internal/memorystate.ReadWorking":                  "KOP-445: package group not converted yet",
	"internal/memorystate.Search":                       "KOP-445: package group not converted yet",
	"internal/outboundstate.PruneSucceeded":             "KOP-445: package group not converted yet",
	"internal/outboundstate.Replay":                     "KOP-445: package group not converted yet",
	"internal/pluginstate.ListInstalled":                "KOP-445: package group not converted yet",
	"internal/providerview.ReadAvailableModels":         "KOP-445: package group not converted yet",
	"internal/routingview.ReadDiagnostics":              "KOP-445: package group not converted yet",
	"internal/sessionstate.CreateSession":               "KOP-445: package group not converted yet",
	"internal/sessionstate.ReadMessages":                "KOP-445: package group not converted yet",
	"internal/sessionstate.ReadSession":                 "KOP-445: package group not converted yet",
	"internal/sessionstate.ReadSessions":                "KOP-445: package group not converted yet",
	"internal/statsview.GenerateRecommendationAnalysis": "KOP-445: package group not converted yet",
	"internal/statsview.ReadCacheStats":                 "KOP-445: package group not converted yet",
	"internal/statsview.ReadCapacity":                   "KOP-445: package group not converted yet",
	"internal/statsview.ReadCosts":                      "KOP-445: package group not converted yet",
	"internal/statsview.ReadEfficiency":                 "KOP-445: package group not converted yet",
	"internal/statsview.ReadExerciseRuns":               "KOP-445: package group not converted yet",
	"internal/statsview.ReadExerciseScorecard":          "KOP-445: package group not converted yet",
	"internal/statsview.ReadModelSelections":            "KOP-445: package group not converted yet",
	"internal/statsview.ReadRecommendations":            "KOP-445: package group not converted yet",
	"internal/statsview.ReadThrottleStats":              "KOP-445: package group not converted yet",
	"internal/statsview.ReadTimeseries":                 "KOP-445: package group not converted yet",
	"internal/statsview.ReadTransactions":               "KOP-445: package group not converted yet",
	"internal/statusview.ReadAgentStatus":               "KOP-445: package group not converted yet",
	"internal/themestate.Catalog":                       "KOP-445: package group not converted yet",
	"internal/themestate.CatalogOnly":                   "KOP-445: package group not converted yet",
	"internal/tracestate.DelegationStats":               "KOP-445: package group not converted yet",
	"internal/tracestate.GetReactTrace":                 "KOP-445: package group not converted yet",
	"internal/tracestate.GetTrace":                      "KOP-445: package group not converted yet",
	"internal/tracestate.HealthFromStages":              "KOP-445: package group not converted yet",
	"internal/tracestate.ListDelegationOutcomes":        "KOP-445: package group not converted yet",
	"internal/tracestate.ListObservabilityTraces":       "KOP-445: package group not converted yet",
	"internal/tracestate.ListTraces":                    "KOP-445: package group not converted yet",
	"internal/tracestate.ReplayTrace":                   "KOP-445: package group not converted yet",
	"internal/tracestate.SearchTraces":                  "KOP-445: package group not converted yet",
	"internal/tracestate.TraceFlow":                     "KOP-445: package group not converted yet",
	"internal/walletstate.ReadSwaps":                    "KOP-445: package group not converted yet",
	"internal/walletstate.ReadTaxPayouts":               "KOP-445: package group not converted yet",
	"internal/workspacestate.BuildState":                "KOP-445: package group not converted yet",
	"internal/workspacestate.CanvasSystems":             "KOP-445: package group not converted yet",
}

// untypedReadModels returns every exported function or method in a read-model
// package whose results include map[string]any, directly or as the element of
// a slice, array or pointer.
func untypedReadModels(pkgs []*packages.Package) map[string]bool {
	found := map[string]bool{}
	for _, p := range pkgs {
		if !readModelPkg.MatchString(p.PkgPath) {
			continue
		}
		scope := p.Types.Scope()
		for _, name := range scope.Names() {
			obj := scope.Lookup(name)
			if !obj.Exported() {
				continue
			}
			if fn, ok := obj.(*types.Func); ok {
				if returnsAnyMap(fn) {
					found[rel(p.PkgPath)+"."+fn.Name()] = true
				}
				continue
			}
			tn, ok := obj.(*types.TypeName)
			if !ok {
				continue
			}
			named, ok := tn.Type().(*types.Named)
			if !ok {
				continue
			}
			for i := 0; i < named.NumMethods(); i++ {
				m := named.Method(i)
				if m.Exported() && returnsAnyMap(m) {
					found[rel(p.PkgPath)+"."+tn.Name()+"."+m.Name()] = true
				}
			}
		}
	}
	return found
}

func returnsAnyMap(fn *types.Func) bool {
	res := fn.Type().(*types.Signature).Results()
	for i := 0; i < res.Len(); i++ {
		if isAnyMap(res.At(i).Type()) {
			return true
		}
	}
	return false
}

// isAnyMap reports whether t is map[string]any, or a slice, array or pointer
// of it. A named type whose underlying type is map[string]any counts too: a
// new name does not give the keys a shape.
func isAnyMap(t types.Type) bool {
	for {
		switch u := t.(type) {
		case *types.Slice:
			t = u.Elem()
			continue
		case *types.Array:
			t = u.Elem()
			continue
		case *types.Pointer:
			t = u.Elem()
			continue
		}
		break
	}
	m, ok := t.Underlying().(*types.Map)
	if !ok {
		return false
	}
	k, ok := m.Key().Underlying().(*types.Basic)
	if !ok || k.Kind() != types.String {
		return false
	}
	iface, ok := m.Elem().Underlying().(*types.Interface)
	return ok && iface.Empty()
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// TestReadModels_ReturnTypedStructs fails when an exported read-model
// function returns map[string]any and is not in knownUntypedReadModels, and
// when an allowlisted function no longer does.
func TestReadModels_ReturnTypedStructs(t *testing.T) {
	pkgs := loadTyped(t)
	matched := 0
	for _, p := range pkgs {
		if readModelPkg.MatchString(p.PkgPath) {
			matched++
		}
	}
	// Prove the sweep sees the read-model packages. If none match, the
	// pattern no longer matches the tree and the check passes vacuously.
	if matched == 0 {
		t.Fatal("no package matches readModelPkg — the pattern is matching nothing; update it to match the code")
	}
	found := untypedReadModels(pkgs)
	for _, fn := range sortedKeys(found) {
		if _, ok := knownUntypedReadModels[fn]; !ok {
			t.Errorf("%s returns map[string]any — return a named struct with json tags so the compiler checks the API shape; do not add it to knownUntypedReadModels", fn)
		}
	}
	for fn := range knownUntypedReadModels {
		if !found[fn] {
			t.Errorf("knownUntypedReadModels entry %s no longer returns map[string]any (or no longer exists) — delete it so the ratchet holds", fn)
		}
	}
}

// TestReadModels_RatchetDetects proves the check can fail. It type-checks a
// synthetic read-model package and expects a new untyped return to be found,
// a typed struct return to pass, and an unused allowlist entry to be stale.
func TestReadModels_RatchetDetects(t *testing.T) {
	const src = `package demostate

type Typed struct{ Name string ` + "`json:\"name\"`" + ` }
type Store struct{}

func Map() map[string]any                 { return nil }
func List() []map[string]any              { return nil }
func Good() Typed                         { return Typed{} }
func (Store) Get() (map[string]any, error) { return nil, nil }
func unexported() map[string]any          { return nil }
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "demo.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	path := module + "/internal/demostate"
	tp, err := (&types.Config{}).Check(path, fset, []*ast.File{f}, nil)
	if err != nil {
		t.Fatal(err)
	}
	found := untypedReadModels([]*packages.Package{{PkgPath: path, Types: tp}})
	want := []string{"internal/demostate.List", "internal/demostate.Map", "internal/demostate.Store.Get"}
	if got := sortedKeys(found); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("found = %v, want %v", got, want)
	}
	// A package outside the *state/*view pattern is not a read model.
	if other := untypedReadModels([]*packages.Package{{PkgPath: module + "/internal/demo", Types: tp}}); len(other) != 0 {
		t.Errorf("non-read-model package matched: %v", other)
	}
}
