package main

// slop_audit_test.go is the MECHANICAL half of the pre-release slop audit.
//
// "Slop" here means the specific residue that accumulates when code is produced quickly and reviewed
// by whoever wrote it: work that looks finished and is not. It is not a style opinion, and this file
// deliberately checks none of the things a linter already covers.
//
// The three classes below are the ones this project has actually shipped, each caught late and each
// by luck rather than by a gate:
//
//  1. DEAD ON ARRIVAL -- a feature built, tested, and never called. The salience ranker had zero
//     production call sites (#331). d.maintenanceScratchpadDistiller was written "for the daemon's
//     maintenance pass" and referenced nowhere (#349). Both had good unit tests. Unit tests cannot
//     see that nobody calls the thing.
//
//  2. TESTS THAT CANNOT FAIL -- a test body with no assertion, or one whose assertions cannot
//     distinguish the fix from the defect. This release found several by mutation, including two the
//     author (me) wrote in the commit that was fixing exactly this class.
//
//  3. UNFINISHED-WORK MARKERS -- TODO/FIXME/HACK/XXX/STUB. The project rule is that these are never
//     committed: do the work now, or file it. A marker is a deferral with no owner and no date.
//
// The JUDGMENT half -- fabricated claims, over-engineering, invented metrics, comment bloat, guards
// that guard nothing -- cannot be mechanised and lives in the `slop-audit` skill. This file exists so
// the mechanical part is not re-litigated by hand every release, not to replace that reading.

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// slopScanRoots are the trees the audit reads. Generated output, vendored code and the docs tree are
// excluded because a marker or an uncalled helper there means something different.
var slopScanRoots = []string{"internal", "cmd", "scripts"}

// knownUnfinishedMarkers is the RATCHET for class 3. It is zero, and lowering something already at
// zero is not possible -- so this constant exists to make the intent explicit and to give a
// deliberate edit point if a marker is ever genuinely justified. Raising it requires saying why in
// the same diff.
const knownUnfinishedMarkers = 0

var unfinishedMarkerRE = regexp.MustCompile(`(?i)//\s*(TODO|FIXME|HACK|XXX|STUB)\b`)

// TestSlopAudit_NoUnfinishedWorkMarkers enforces the project rule that unfinished-work markers are
// never committed.
//
// A marker is a deferral with no owner, no date and no issue: it reads as tracked work and is not.
// The rule is do it now or file it, and this is what makes the rule true rather than aspirational.
func TestSlopAudit_NoUnfinishedWorkMarkers(t *testing.T) {
	t.Parallel()

	var found []string
	for _, path := range slopGoFiles(t, false) {
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		for i, line := range strings.Split(string(src), "\n") {
			// The exercise-prompt corpus names these markers as SUBJECT MATTER (a benchmark task
			// asks the agent to find them), which is not a marker on this codebase's own work.
			if strings.Contains(line, "marker comments developers leave behind") {
				continue
			}
			if m := unfinishedMarkerRE.FindString(line); m != "" {
				found = append(found, relPath(t, path)+":"+itoa(i+1)+"  "+strings.TrimSpace(line))
			}
		}
	}
	sort.Strings(found)
	if len(found) > knownUnfinishedMarkers {
		t.Errorf("unfinished-work markers committed (%d, ratchet allows %d):\n  %s\n\n"+
			"A marker is a deferral with no owner and no date, and it reads as tracked work. Do the work\n"+
			"now, or file it and reference the issue in a normal comment.",
			len(found), knownUnfinishedMarkers, strings.Join(found, "\n  "))
	}
}

// knownInertTests is the RATCHET for class 2: the tests that already cannot fail when this gate was
// introduced. It exists so the gate can be turned on today rather than after a 72-test cleanup, and
// so a NEW inert test fails BY NAME instead of disappearing into a count.
//
// Be clear about what this list is and is not. It was produced by running the detector, sampling it,
// and confirming the sampled findings were genuine -- TestBodyLimit_Enforcement sends no over-limit
// body, TestContextBuilder_SetMemory calls a setter and stops, TestApprovalManager_ExpireTimedOut
// says in its own comment that it only checks for a panic. It was NOT adjudicated entry by entry.
// Some of these are defensible (a concurrency exerciser that fails only under -race, an
// architecture test whose real assertion is that it compiles); most are coverage padding whose name
// claims more than the body delivers.
//
// The number may go DOWN. It may not go up: a new entry means someone wrote a green light with
// nothing behind it, and that should cost a conversation rather than a line in a diff.
var knownInertTests = map[string]struct{}{
	"cmd/cmd_test.go: TestInitLogger":                                                                         {},
	"cmd/root_test.go: TestInitConfig_NoFile":                                                                 {},
	"cmd/subcommands_more_test.go: TestSubcommands_NoUnusedImports":                                           {},
	"internal/agent/agent_coverage_learning_test.go: TestPersistLearnedSkill":                                 {},
	"internal/agent/agent_coverage_learning_test.go: TestReinforceLearning":                                   {},
	"internal/agent/context_coverage_test.go: TestContextBuilder_SetMemory":                                   {},
	"internal/agent/context_coverage_test.go: TestContextBuilder_SetSystemPrompt":                             {},
	"internal/agent/context_coverage_test.go: TestContextBuilder_SetTools":                                    {},
	"internal/agent/learning_test.go: TestDetectProcedure_CapsAt200":                                          {},
	"internal/agent/loop_continuation_test.go: TestLoop_ReflectDetectsInlineContinueExecution":                {},
	"internal/agent/loop_continuation_test.go: TestLoop_ReflectDetectsMidMessageContinueExecution":            {},
	"internal/agent/memory/architecture_test.go: TestArchitecture_ConsolidationHasDistiller":                  {},
	"internal/agent/memory/architecture_test.go: TestArchitecture_ConsolidationHasEmbedClient":                {},
	"internal/agent/memory/architecture_test.go: TestArchitecture_ConsolidationReportHasSuperseded":           {},
	"internal/agent/memory/architecture_test.go: TestArchitecture_ManagerHasEmbedClient":                      {},
	"internal/agent/memory/architecture_test.go: TestArchitecture_RetrievalMetricsHasCollapseSignals":         {},
	"internal/agent/memory/architecture_test.go: TestArchitecture_RetrievalMetricsHasMode":                    {},
	"internal/agent/memory/architecture_test.go: TestArchitecture_RetrieverHasCompleter":                      {},
	"internal/agent/memory/compaction_runner_test.go: TestRunCompactionDigest_NoStore_NoPanic":                {},
	"internal/agent/memory/session_continuity_test.go: TestEmbeddingClassification_Financial":                 {},
	"internal/agent/memory/session_continuity_test.go: TestEmbeddingClassification_Threshold":                 {},
	"internal/agent/orchestration/orchestration_subagent_test.go: TestSubagentManager_MarkError_UnknownAgent": {},
	"internal/agent/policy/approvals_test.go: TestApprovalManager_ExpireTimedOut":                             {},
	"internal/agent/tools/mcp_bridge_test.go: TestMcpBridgeTool_ImplementsTool":                               {},
	"internal/agent/workspace_test.go: TestWorkspace_ConcurrentAccess":                                        {},
	"internal/api/exercise_runs_test.go: TestExerciseRunRegistry_ConcurrentProgress":                          {},
	"internal/api/middleware_coverage_test.go: TestBodyLimit_Enforcement":                                     {},
	"internal/api/middleware_coverage_test.go: TestEventBus_Basic":                                            {},
	"internal/api/responsewriter_test.go: TestResponseWriter_FlushNonFlusher":                                 {},
	"internal/api/routes/health_test.go: TestGetConfig":                                                       {},
	"internal/api/ws_test.go: TestEventBus_NoSubscribers":                                                     {},
	"internal/browser/browser_test.go: TestCarbonylHelperProcess":                                             {},
	"internal/channel/telegram_coverage_test.go: TestTelegramSend_ChunksAndFallback":                          {},
	"internal/channel/telegram_mock_test.go: TestTelegramAdapter_Send_NonOK":                                  {},
	"internal/core/config_watcher_test.go: TestChangedFields":                                                 {},
	"internal/core/config_watcher_test.go: TestConfigWatcher_DoubleRegister":                                  {},
	"internal/core/config_watcher_test.go: TestConfigWatcher_EmptyFilePathDefaults":                           {},
	"internal/core/config_watcher_test.go: TestOwnedConfigFields_PrefixClaimCoversChildren":                   {},
	"internal/core/config_watcher_test.go: TestReload_ReportsOnlyWhatItActuallyApplied":                       {},
	"internal/core/errors_coverage_test.go: TestOrDone_ContextCancelled":                                      {},
	"internal/core/spinner_test.go: TestSpinStopIsIdempotent":                                                 {},
	"internal/core/spinner_test.go: TestSpinWhileBlocking_ConcurrentStop":                                     {},
	"internal/daemon/daemon_adapters_skill_test.go: TestIngestorAdapter_IngestTurn":                           {},
	"internal/daemon/daemon_adapters_skill_test.go: TestNicknameAdapter_Refine_EmptyResponse":                 {},
	"internal/daemon/daemon_adapters_skill_test.go: TestNicknameAdapter_Refine_TooLongTitle":                  {},
	"internal/daemon/daemon_coverage_test.go: TestDaemon_StopIdempotent":                                      {},
	"internal/daemon/daemon_coverage_test.go: TestInstall_InvalidConfig":                                      {},
	"internal/daemon/daemon_coverage_test.go: TestStatus_NotInstalled":                                        {},
	"internal/daemon/daemon_test.go: TestDaemon_ImplementsServiceInterface":                                   {},
	"internal/daemon/embedder_runtime_rebind_test.go: TestRuntimeRebindWatcher_NoopWhenBundledEngine":         {},
	"internal/daemon/sidecar_quiesce_test.go: TestQuiesceBundledSidecarsWaitsForExit":                         {},
	"internal/llm/coverage_boost_stream_test.go: TestService_RecordCost_NilStore":                             {},
	"internal/llm/coverage_boost_stream_test.go: TestService_RecordCost_UnknownProvider":                      {},
	"internal/llm/inference_caller_diag_test.go: TestRecordTerminalInferenceFailureCaller_NoPanic":            {},
	"internal/llm/key_resolver_test.go: TestKeyResolver_ConcurrentSwapAndReadIsRaceFree":                      {},
	"internal/mcp/manager_test.go: TestConnectionManager_CloseAll_Empty":                                      {},
	"internal/parity/resolved_gaps_test.go: TestParity_G003_Documented":                                       {},
	"internal/parity/resolved_gaps_test.go: TestParity_G004_Documented":                                       {},
	"internal/parity/resolved_gaps_test.go: TestParity_G033_ToolsExist":                                       {},
	"internal/parity/resolved_gaps_test.go: TestParity_G063_Documented":                                       {},
	"internal/pipeline/coverage_boost_inference_test.go: TestStoreTrace_NilStore":                             {},
	"internal/pipeline/coverage_boost_inference_test.go: TestStoreTrace_WithStore":                            {},
	"internal/pipeline/coverage_boost_test.go: TestTraceRecorder_AnnotateNilSpan":                             {},
	"internal/pipeline/guard_context_test.go: TestApplyFullWithContext_NilContext":                            {},
	"internal/pipeline/observer_dispatch_test.go: TestObserverDispatch_NoObservers":                           {},
	"internal/pipeline/post_turn_test.go: TestPostTurnIngest_EmptyContent":                                    {},
	"internal/pipeline/post_turn_test.go: TestPostTurnIngest_NilWorker":                                       {},
	"internal/pipeline/sandbox_propagation_test.go: TestSandboxPropagation_UnwiredConfigFieldsAreDocumented":  {},
	"internal/pipeline/stage_watchdog_test.go: TestTraceRecorder_CurrentSpan_ConcurrentSafe":                  {},
	"internal/pipeline/wave8_test.go: TestCapabilityMappingDocExists":                                         {},
	"internal/pipeline/wave8_test.go: TestEventBus_NonBlocking":                                               {},
	"internal/proc/process_test.go: TestHelperProcess":                                                        {},
}

// TestSlopAudit_NoTestsThatCannotFail catches class 2 at its most basic: a test function whose body
// contains no assertion at all.
//
// It cannot judge whether an assertion is SENSITIVE -- that is what mutation testing is for, and the
// skill requires it on every behavioural claim. What it can do is refuse the degenerate case, which
// is the one that survives review precisely because it looks like coverage: a green test, a real
// name, and nothing that can ever go red.
func TestSlopAudit_NoTestsThatCannotFail(t *testing.T) {
	t.Parallel()

	// Helpers legitimately assert on the caller's behalf, and a test that only calls helpers is
	// fine. So a body counts as asserting if it reaches ANY of these, directly or through a call.
	assertive := map[string]bool{
		"Error": true, "Errorf": true, "Fatal": true, "Fatalf": true,
		"Skip": true, "Skipf": true, "SkipNow": true, "Fail": true, "FailNow": true,
	}

	var inert []string
	stillInert := map[string]struct{}{}
	for _, path := range slopGoFiles(t, true) {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			continue
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil || !strings.HasPrefix(fn.Name.Name, "Test") || fn.Recv != nil {
				continue
			}
			if bodyAssertsOrDelegates(fn.Body, assertive, f) {
				continue
			}
			entry := relPath(t, path) + ": " + fn.Name.Name
			if _, known := knownInertTests[entry]; known {
				stillInert[entry] = struct{}{}
				continue
			}
			inert = append(inert, entry)
		}
	}
	sort.Strings(inert)
	if len(inert) > 0 {
		t.Errorf("NEW tests that contain no assertion and no call that could assert, so they cannot fail:\n  %s\n\n"+
			"A test that cannot go red is not coverage; it is a green light with nothing behind it, and it is\n"+
			"more dangerous than no test because it makes the path look covered. Give it an assertion that\n"+
			"distinguishes the fix from the defect, and mutation-prove that it does.",
			strings.Join(inert, "\n  "))
	}

	// A stale allowlist entry is its own defect: it inflates the apparent backlog, and worse, it
	// keeps a name exempt that no longer needs the exemption -- so a future test reusing that name
	// would be waved through.
	var stale []string
	for entry := range knownInertTests {
		if _, still := stillInert[entry]; !still {
			stale = append(stale, entry)
		}
	}
	sort.Strings(stale)
	if len(stale) > 0 {
		t.Errorf("knownInertTests lists tests that now assert, or no longer exist (%d):\n  %s\n\n"+
			"Remove them from the allowlist so the ratchet records the real remaining backlog.",
			len(stale), strings.Join(stale, "\n  "))
	}
}

// bodyAssertsOrDelegates reports whether a test body can fail: it asserts directly, calls a helper
// in the same file (which may assert), or spawns subtests.
func bodyAssertsOrDelegates(body *ast.BlockStmt, assertive map[string]bool, file *ast.File) bool {
	localFuncs := map[string]bool{}
	for _, d := range file.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok {
			localFuncs[fn.Name.Name] = true
		}
	}
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		if found {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		switch fn := call.Fun.(type) {
		case *ast.SelectorExpr:
			// t.Errorf, require.NoError, t.Run(...) -- any of these can fail the test.
			if assertive[fn.Sel.Name] || fn.Sel.Name == "Run" {
				found = true
			}
			// A helper reached through a receiver (h.assertThing) can assert too.
			if strings.HasPrefix(strings.ToLower(fn.Sel.Name), "assert") ||
				strings.HasPrefix(strings.ToLower(fn.Sel.Name), "require") ||
				strings.HasPrefix(strings.ToLower(fn.Sel.Name), "expect") {
				found = true
			}
		case *ast.Ident:
			// A package-local helper: assume it may assert rather than reporting a false positive.
			if localFuncs[fn.Name] {
				found = true
			}
		}
		return true
	})
	return found
}

// slopGoFiles returns the Go files under the scan roots. tests=true selects _test.go files only;
// tests=false selects non-test files only.
func slopGoFiles(t *testing.T, tests bool) []string {
	t.Helper()
	root := repoRootForSlop(t)
	var out []string
	for _, sub := range slopScanRoots {
		_ = filepath.Walk(filepath.Join(root, sub), func(path string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() {
				return nil
			}
			if !strings.HasSuffix(path, ".go") {
				return nil
			}
			// Never scan a worktree copy: a review worktree holds a second full checkout, and every
			// finding in it would be a duplicate of one already reported from the real tree.
			if strings.Contains(path, "/.claude/worktrees/") || strings.Contains(path, "/vendor/") {
				return nil
			}
			if strings.HasSuffix(path, "_test.go") == tests {
				out = append(out, path)
			}
			return nil
		})
	}
	if len(out) == 0 {
		t.Fatal("no Go files found under the scan roots; the audit would pass vacuously")
	}
	return out
}

func repoRootForSlop(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found")
		}
		dir = parent
	}
}

func relPath(t *testing.T, path string) string {
	t.Helper()
	rel, err := filepath.Rel(repoRootForSlop(t), path)
	if err != nil {
		return path
	}
	return rel
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
