// Raw-SQL ratchet (KOP-4). SQL belongs to the persistence layer: internal/db
// and the *state packages. Every other package reaches the database through a
// repository that db owns. Today many packages still run SQL directly, so
// knownRawSQL lists them file by file, with the call count. The test fails
// when a file gains a call or a new file starts one, and when a count goes
// down without the list going down with it, so the list can only shrink.
package archfitness

import (
	"fmt"
	"go/types"
	"sort"
	"strings"
	"testing"

	"golang.org/x/tools/go/packages"
)

// rawSQLMethods are the database/sql methods that send SQL text.
var rawSQLMethods = map[string]bool{
	"Exec": true, "ExecContext": true,
	"Query": true, "QueryContext": true,
	"QueryRow": true, "QueryRowContext": true,
	"Prepare": true, "PrepareContext": true,
}

// sqlOwner reports whether pkg may send SQL text: the store and its
// subpackages, and the *state packages that own their tables.
func sqlOwner(pkg string) bool {
	if under(pkg, module+"/internal/db") {
		return true
	}
	rel := strings.TrimPrefix(pkg, module+"/internal/")
	return !strings.Contains(rel, "/") && strings.HasSuffix(rel, "state")
}

// sqlDBMethodSignatures gives the parameter and result types of each
// (*sql.DB) raw-SQL method. A wrapper or local interface with the same
// shape (db.Store.ExecContext, a narrow "execer") sends SQL text too.
func sqlDBMethodSignatures(t *testing.T, pkgs []*packages.Package) map[string]*types.Signature {
	t.Helper()
	var sqlPkg *types.Package
	for _, p := range pkgs {
		if imp, ok := p.Imports["database/sql"]; ok && imp.Types != nil {
			sqlPkg = imp.Types
			break
		}
	}
	if sqlPkg == nil {
		t.Fatal("database/sql not in the loaded dependency set — the raw-SQL matcher cannot work")
	}
	dbType := sqlPkg.Scope().Lookup("DB").Type()
	out := map[string]*types.Signature{}
	for name := range rawSQLMethods {
		m, _, _ := types.LookupFieldOrMethod(dbType, true, sqlPkg, name)
		fn, ok := m.(*types.Func)
		if !ok {
			t.Fatalf("(*sql.DB).%s not found — update rawSQLMethods", name)
		}
		out[name] = fn.Type().(*types.Signature)
	}
	return out
}

// knownRawSQL maps a module-relative file to its raw-SQL call count today.
// Lower a count, or delete the entry, in the same change that moves the SQL
// behind a db repository. Never raise one or add a file.
var knownRawSQL = map[string]int{
	"cmd/admin/mechanic_diagnostics.go":                       3,
	"cmd/agent/ingest.go":                                     1,
	"cmd/models/models_churn.go":                              2,
	"cmd/models/models_exercise_run.go":                       7,
	"cmd/traces/replay.go":                                    1,
	"internal/agent/abuse.go":                                 2,
	"internal/agent/ingest.go":                                1,
	"internal/agent/learning.go":                              3,
	"internal/agent/memory/consolidation.go":                  4,
	"internal/agent/memory/consolidation_distillation.go":     2,
	"internal/agent/memory/consolidation_phases.go":           10,
	"internal/agent/memory/consolidation_phases_lifecycle.go": 13,
	"internal/agent/memory/consolidation_promotion.go":        2, // moved from consolidation_phases_lifecycle.go (line cap), not new SQL
	"internal/agent/memory/consolidation_phases_named.go":     8,
	"internal/agent/memory/consolidation_scope.go":            6,
	"internal/agent/memory/consolidation_tool_efficacy.go":    1,
	"internal/agent/memory/executive.go":                      6,
	"internal/agent/memory/executive_format.go":               2,
	"internal/agent/memory/graph.go":                          2,
	"internal/agent/memory/index.go":                          1,
	"internal/agent/memory/manager.go":                        4,
	"internal/agent/memory/manager_store.go":                  10,
	"internal/agent/memory/policy_ingestion.go":               3,
	"internal/agent/memory/retrieval.go":                      1,
	"internal/agent/memory/retrieval_episodic.go":             6,
	"internal/agent/memory/retrieval_path_telemetry.go":       1,
	"internal/agent/memory/retrieval_tiers.go":                3,
	"internal/agent/memory/retrieval_tiers_graph.go":          1,
	"internal/agent/memory/retrieval_tiers_procedural.go":     10,
	"internal/agent/memory/retrieval_tiers_relationship.go":   4,
	"internal/agent/memory/retrieval_working.go":              4,
	"internal/agent/memory/scratchpad.go":                     13,
	"internal/agent/memory/semantic_supersession.go":          3,
	"internal/agent/memory/workflow.go":                       9,
	"internal/agent/memory/working_persistence.go":            8,
	"internal/agent/tools/cron.go":                            2,
	"internal/agent/tools/data.go":                            6,
	"internal/agent/tools/data_mutations.go":                  9,
	"internal/agent/tools/introspection_status.go":            7,
	"internal/agent/tools/memory_recall.go":                   5,
	"internal/agent/tools/memory_recall_tier.go":              1,
	"internal/agent/tools/memory_recall_tool_output.go":       1,
	"internal/agent/tools/memory_search.go":                   6,
	"internal/core/config_change_events.go":                   1,
	"internal/core/config_local_chat_host.go":                 1,
	"internal/core/config_service.go":                         1,
	"internal/daemon/approval_reconciler.go":                  1,
	"internal/daemon/cron_side_effects.go":                    1,
	"internal/daemon/daemon_adapters_recording.go":            1,
	"internal/daemon/daemon_build_channels.go":                1,
	"internal/daemon/daemon_handlers.go":                      2,
	"internal/daemon/daemon_pollers.go":                       1,
	"internal/daemon/skill_inventory.go":                      1,
	"internal/daemon/wallet_poller.go":                        2,
	"internal/llm/inference_budget.go":                        1,
	"internal/llm/latency.go":                                 1,
	"internal/llm/quality.go":                                 1,
	"internal/llm/service_cost.go":                            1,
	"internal/llm/service_selection.go":                       1,
	"internal/mechanic/capability_domain.go":                  2,
	"internal/mechanic/instance_maturity.go":                  1,
	"internal/mechanic/loops_domain.go":                       6,
	"internal/mechanic/plugins_skills_domain.go":              2,
	"internal/mechanic/scratchpad_domain.go":                  7,
	"internal/mechanic/scratchpad_drift_domain.go":            1,
	"internal/mechanic/wiring_domain.go":                      1,
	"internal/modelbench/sender.go":                           1,
	"internal/operator/candidates.go":                         1,
	"internal/pipeline/botcmd/bot_commands.go":                4,
	"internal/pipeline/botcmd/bot_commands_admin.go":          3,
	"internal/pipeline/botcmd/cron_status.go":                 3,
	"internal/pipeline/consent.go":                            5,
	"internal/pipeline/pipeline_gaps.go":                      1,
	"internal/pipeline/pipeline_gaps_quality.go":              1,
	"internal/pipeline/pipeline_guard_context.go":             3,
	"internal/pipeline/pipeline_run_stages_inference.go":      1,
	"internal/pipeline/pipeline_run_stages_scheduler.go":      1,
	"internal/pipeline/pipeline_stages_inference.go":          1,
	"internal/pipeline/pipeline_stages_session.go":            4,
	"internal/pipeline/pipeline_stages_synthesis.go":          1,
	"internal/pipeline/pipeline_utils.go":                     2,
	"internal/pipeline/posturn/post_turn.go":                  4,
	"internal/pipeline/posturn/post_turn_reflection.go":       5,
	"internal/pipeline/turn_finalize.go":                      1,
	"internal/pipeline/turndiag/turn_diagnostics_db.go":       8,
	"internal/schedule/tasks.go":                              4,
	"internal/schedule/worker.go":                             8,
	"internal/schedule/worker_circuit.go":                     4,
	"internal/schedule/worker_lease.go":                       4,
	"internal/schedule/worker_run_policy.go":                  3,
}

func TestCalls_RawSQLOnlyInPersistenceLayer(t *testing.T) {
	pkgs := loadTyped(t)

	want := sqlDBMethodSignatures(t, pkgs)

	found := map[string]int{}
	ownerCalls := 0
	calls := methodCalls(pkgs, func(fn *types.Func) bool {
		sig, ok := want[fn.Name()]
		if !ok {
			return false
		}
		got := fn.Type().(*types.Signature)
		return types.Identical(got.Params(), sig.Params()) && types.Identical(got.Results(), sig.Results())
	})
	for _, c := range calls {
		if sqlOwner(c.pkg.PkgPath) {
			ownerCalls++
			continue
		}
		file := relPos(c.pos)
		file = file[:strings.Index(file, ":")]
		found[file]++
	}

	var added, stale []string
	for f, n := range found {
		switch k, ok := knownRawSQL[f]; {
		case !ok:
			added = append(added, fmt.Sprintf("%s: %d new raw-SQL call(s)", f, n))
		case n > k:
			added = append(added, fmt.Sprintf("%s: %d raw-SQL calls, ratchet allows %d", f, n, k))
		case n < k:
			stale = append(stale, fmt.Sprintf("%q: %d, // was %d", f, n, k))
		}
	}
	for f := range knownRawSQL {
		if _, ok := found[f]; !ok {
			stale = append(stale, fmt.Sprintf("%q has no raw SQL now — delete the entry", f))
		}
	}
	sort.Strings(added)
	sort.Strings(stale)
	for _, a := range added {
		t.Errorf("new raw SQL outside the persistence layer: %s — add a method to a db repository instead; do not raise knownRawSQL", a)
	}
	for _, s := range stale {
		t.Errorf("knownRawSQL is stale, lower it so the ratchet holds: %s", s)
	}

	// The store itself sends SQL. If the matcher misses those calls, it
	// misses them everywhere and the check passes vacuously.
	if ownerCalls == 0 {
		t.Fatal("found no raw-SQL call in internal/db — the matcher is matching nothing; update it to match the code")
	}
}
