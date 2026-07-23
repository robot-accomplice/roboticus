package main

// slop_dead_exports_test.go — class 1 (DEAD ON ARRIVAL), for the symbols staticcheck structurally
// cannot report.
//
// `staticcheck -unused` treats an EXPORTED symbol as potentially consumed by another module, so it
// never reports one. For `internal/` that assumption is always false: nothing outside this module
// can import it, so an exported symbol with no in-tree reference is dead, full stop. That blind spot
// hid eight fully-formed types — JSON tags, doc comments, one under a section header announcing a
// subsystem — each of which read as capability and was referenced nowhere (#364).
//
// It is a companion to the inert-test detector, not a duplicate: that one asks whether a test can
// fail, this one asks whether a symbol is reached at all.

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// knownDeadExports is the RATCHET, seeded at the population this detector found on its first run.
//
// The eight symbols in #364 were deleted rather than listed. These 34 are what the detector found
// BEYOND that report -- the same class, an order of magnitude more of it, invisible to every tool in
// the pipeline for the same reason. They are burned down in the following commits; the ratchet is
// here so the number cannot grow while that happens, which is how the inert-test backlog went from
// 43 to zero and the mechanic coverage gaps from 19 to zero.
//
// An entry is NOT an exemption. It is a defect with a queue position.
var knownDeadExports = map[string]struct{}{
	"internal/agent/device_manager.go: GenerateDeviceIdentity":                   {},
	"internal/agent/device_manager.go: NewDeviceManager":                         {},
	"internal/agent/device_manager.go: VerifySignature":                          {},
	"internal/agent/memory/compaction.go: TextOverlapScore":                      {},
	"internal/agent/memory/executive.go: IsExecutiveEntryType":                   {},
	"internal/agent/memory/obsidian_scan.go: NewObsidianScanner":                 {},
	"internal/agent/protocol_rescue.go: HasProtocolLeak":                         {},
	"internal/agent/protocol_rescue.go: StripProtocolLeaks":                      {},
	"internal/agent/tools/prune.go: SelectToolDefs":                              {},
	"internal/agent/tools/semantics.go: ReadsRuntimeContext":                     {},
	"internal/agent/tools/semantics_webread.go: ContainsBrowserAccessibilityRef": {},
	"internal/browser/backend.go: NewCdpBackend":                                 {},
	"internal/browser/browser_mode.go: IsActuationKind":                          {},
	"internal/channel/a2a.go: ValidateTimestamp":                                 {},
	"internal/core/config_lifecycle.go: DaemonLifecycle":                         {},
	"internal/core/config_lifecycle.go: SetDaemonLifecycle":                      {},
	"internal/core/config_service.go: WritePluginFile":                           {},
	"internal/core/config_watcher.go: NewConfigWatcherWithLifecycle":             {},
	"internal/core/style.go: SpinnerFrame":                                       {},
	"internal/db/exercise_repo.go: LatestExerciseResults":                        {},
	"internal/db/exercise_repo.go: ModelsWithExerciseResults":                    {},
	"internal/db/revenue_scoring.go: ScoreRevenueOpportunity":                    {},
	"internal/db/revenue_scoring.go: ScoreRevenueOpportunityWithFeedback":        {},
	"internal/db/timeutil.go: FormatTime":                                        {},
	"internal/db/timeutil.go: ParseTime":                                         {},
	"internal/db/vector_partitioned.go: NewPartitionedIndexBrute":                {},
	"internal/llm/gpu_binary_provision.go: ProvisionGPUBinary":                   {},
	"internal/modelbench/sender.go: WrittenArtifactFromStore":                    {},
	"internal/pipeline/pipeline_utils.go: IsModelProxyRole":                      {},
	"internal/pipeline/pipeline_utils.go: ParseSkillsJSON":                       {},
	"internal/pipeline/pipeline_utils.go: SkillRegistryNamesFromDB":              {},
	"internal/voice/piper.go: DefaultPiperModelPath":                             {},
	"internal/wallet/import.go: GeneratePassphrase":                              {},
	"internal/wallet/secp256k1.go: ZeroizePrivateKey":                            {},
}

// exportedDeclSites collects exported top-level type and func declarations under internal/ and cmd/.
// Methods are excluded: a method is reached through its receiver's interface or via an embedding, and
// deciding that statically is a different and much less certain analysis than this one.
func exportedDeclSites(t *testing.T, files []string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, path := range files {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			continue
		}
		for _, decl := range f.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if d.Recv == nil && d.Name.IsExported() {
					out[d.Name.Name] = relPath(t, path)
				}
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					ts, ok := spec.(*ast.TypeSpec)
					if ok && ts.Name.IsExported() {
						out[ts.Name.Name] = relPath(t, path)
					}
				}
			}
		}
	}
	return out
}

// TestSlopAudit_NoDeadExportedSymbols reports exported symbols under internal/ and cmd/ that nothing
// in the tree references.
//
// A reference is any identifier occurrence outside the declaration itself. Two things are
// deliberately NOT counted:
//
//   - comment text, because describing a symbol is not using it. Eight dead types survived partly on
//     the strength of their own doc comments.
//   - compile-time satisfaction assertions (`var _ Iface = (*T)(nil)`), because they are the exact
//     shape that made stage_deps.go read as live from every angle a tool could take: a file that
//     declares an interface, declares the accessors to satisfy it, then asserts its own satisfaction
//     is a closed loop (#363).
//
// Test files DO count as references. A type used only by tests is over-tested rather than dead, and
// calling that a defect here would push the next author to delete the test instead of the type.
func TestSlopAudit_NoDeadExportedSymbols(t *testing.T) {
	t.Parallel()

	prod := slopGoFiles(t, false)
	all := append(append([]string{}, prod...), slopGoFiles(t, true)...)
	decls := exportedDeclSites(t, prod)

	// One pass over every file, counting identifier occurrences with comments already dropped by the
	// parser and satisfaction assertions skipped explicitly.
	refs := map[string]int{}
	declLine := map[string]token.Pos{}
	for _, path := range all {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			continue
		}
		// Record where each declaration sits so its own name does not count as a use of itself.
		for _, decl := range f.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if d.Recv == nil && d.Name.IsExported() {
					declLine[d.Name.Name] = d.Name.Pos()
				}
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					if ts, ok := spec.(*ast.TypeSpec); ok && ts.Name.IsExported() {
						declLine[ts.Name.Name] = ts.Name.Pos()
					}
				}
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			// Skip the whole `var _ Iface = (*T)(nil)` form.
			if gd, ok := n.(*ast.GenDecl); ok {
				for _, spec := range gd.Specs {
					vs, isVar := spec.(*ast.ValueSpec)
					if !isVar || len(vs.Names) != 1 || vs.Names[0].Name != "_" {
						continue
					}
					return false
				}
			}
			id, ok := n.(*ast.Ident)
			if !ok || !id.IsExported() {
				return true
			}
			if pos, isDecl := declLine[id.Name]; isDecl && pos == id.Pos() {
				return true // the declaration naming itself
			}
			refs[id.Name]++
			return true
		})
	}

	var dead []string
	for name, site := range decls {
		if refs[name] > 0 {
			continue
		}
		entry := site + ": " + name
		if _, known := knownDeadExports[entry]; known {
			continue
		}
		dead = append(dead, entry)
	}
	sort.Strings(dead)

	if len(dead) > 0 {
		t.Errorf("exported symbols under internal/ or cmd/ that NOTHING in this tree references:\n  %s\n\n"+
			"Nothing outside this module can import internal/, so an exported symbol with no in-tree\n"+
			"reference is dead -- and `staticcheck -unused` will never say so, because it assumes an\n"+
			"exported symbol may have an external consumer. Delete it, or wire it and let the wiring\n"+
			"be the reference.", strings.Join(dead, "\n  "))
	}
}

// slopPkgDir is the package directory of a scanned file, used in failure messages.
func slopPkgDir(path string) string { return filepath.Dir(path) }
