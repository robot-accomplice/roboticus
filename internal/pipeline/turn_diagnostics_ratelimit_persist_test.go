package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"kopos/internal/llm"
	"kopos/testutil"
)

// These tests exist because the first version of KOP-191 (#439) SHIPPED BROKEN and every test in
// that change passed. The collector worked, the attribution worked, a live probe against
// a real provider returned the right observation — and none of it reached the database:
//
//   1. provider_rate_limit_json was added to the schema but omitted from the INSERT and
//      UPDATE column lists, so the column was always NULL.
//   2. the observation was attached in stagePostInference, which a terminal inference
//      failure skips entirely, so a record could only ever be produced for turns that
//      SUCCEEDED — the exact inverse of what it is for.
//
// Both were invisible to unit tests of the collector. The only thing that catches them is
// asserting on what is in the DB after the real write path runs, which is what these do.

func recordedObservation(t *testing.T, statuses ...int) *llm.RateLimitCollector {
	t.Helper()
	c := llm.NewRateLimitCollector()
	for _, s := range statuses {
		h := http.Header{}
		h.Set("x-ratelimit-remaining-requests", "7")
		c.Record("deepseek", &http.Response{StatusCode: s, Header: h})
	}
	return c
}

// TestStoreTurnDiagnostics_PersistsTheRateLimitObservation is the round trip the original
// change lacked. It fails if the column is missing from the INSERT or UPDATE.
func TestStoreTurnDiagnostics_PersistsTheRateLimitObservation(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store})

	dr := NewTurnDiagnosticsRecorder("sess-rl", "turn-rl-insert", "api")
	dr.AttachRateLimitCollector(recordedObservation(t, 429))
	pipe.storeTurnDiagnostics(context.Background(), dr)

	var raw string
	if err := store.QueryRowContext(context.Background(),
		`SELECT COALESCE(provider_rate_limit_json, '') FROM turn_diagnostics WHERE turn_id = ?`,
		"turn-rl-insert").Scan(&raw); err != nil {
		t.Fatalf("read back: %v", err)
	}
	if raw == "" {
		t.Fatal("provider_rate_limit_json is empty in the database: the observation was computed " +
			"and then dropped, which is exactly the defect that shipped")
	}
	var obs llm.ProviderRateLimitObservation
	if err := json.Unmarshal([]byte(raw), &obs); err != nil {
		t.Fatalf("stored value is not a decodable observation: %v (%q)", err, raw)
	}
	if obs.PrimaryCause != llm.CauseRateLimited {
		t.Errorf("primary_cause = %q, want %q: a 429 must be attributed, not merely stored",
			obs.PrimaryCause, llm.CauseRateLimited)
	}
	if obs.RemainingRequests != 7 {
		t.Errorf("remaining_requests = %d, want 7: the header value did not survive persistence", obs.RemainingRequests)
	}
}

// TestStoreTurnDiagnostics_UpdatePathAlsoPersistsIt. The write path has two branches and
// the original change would have failed both; a test hitting only INSERT would have
// missed a broken UPDATE. Diagnostics are flushed repeatedly per turn, so UPDATE is in
// fact the common branch.
func TestStoreTurnDiagnostics_UpdatePathAlsoPersistsIt(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store})

	dr := NewTurnDiagnosticsRecorder("sess-rl", "turn-rl-update", "api")
	pipe.storeTurnDiagnostics(context.Background(), dr) // first flush: INSERT, no collector yet

	dr.AttachRateLimitCollector(recordedObservation(t, 402))
	pipe.storeTurnDiagnostics(context.Background(), dr) // second flush: UPDATE

	var raw string
	if err := store.QueryRowContext(context.Background(),
		`SELECT COALESCE(provider_rate_limit_json, '') FROM turn_diagnostics WHERE turn_id = ?`,
		"turn-rl-update").Scan(&raw); err != nil {
		t.Fatalf("read back: %v", err)
	}
	if raw == "" {
		t.Fatal("the UPDATE branch drops provider_rate_limit_json; since diagnostics are flushed " +
			"many times per turn, this is the branch that matters most")
	}
	var obs llm.ProviderRateLimitObservation
	_ = json.Unmarshal([]byte(raw), &obs)
	if obs.PrimaryCause != llm.CauseFundingExhausted {
		t.Errorf("primary_cause = %q, want %q for a 402", obs.PrimaryCause, llm.CauseFundingExhausted)
	}
}

// TestStoreTurnDiagnostics_RecordsWithoutAnyStageHavingRun is the second blocker's test.
// It drives ONLY the flush — no pipeline stages at all — which is what a turn that dies in
// inference actually does. If the attach ever migrates back into a post-inference stage,
// this fails.
func TestStoreTurnDiagnostics_RecordsWithoutAnyStageHavingRun(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store})

	dr := NewTurnDiagnosticsRecorder("sess-rl", "turn-rl-failed", "api")
	dr.SetSummaryField("status", "failed")
	dr.AttachRateLimitCollector(recordedObservation(t, 503))
	pipe.storeTurnDiagnostics(context.Background(), dr)

	var raw string
	if err := store.QueryRowContext(context.Background(),
		`SELECT COALESCE(provider_rate_limit_json, '') FROM turn_diagnostics WHERE turn_id = ?`,
		"turn-rl-failed").Scan(&raw); err != nil {
		t.Fatalf("read back: %v", err)
	}
	if raw == "" {
		t.Fatal("a turn that never reached a post-inference stage recorded no observation; " +
			"failed turns are precisely the ones this record exists to explain")
	}
	var obs llm.ProviderRateLimitObservation
	_ = json.Unmarshal([]byte(raw), &obs)
	// A bare 503 with no throttle or funding signal must stay honest.
	if obs.PrimaryCause != llm.CauseUndetermined {
		t.Errorf("primary_cause = %q, want %q: a 503 alone supports no specific cause",
			obs.PrimaryCause, llm.CauseUndetermined)
	}
}

// TestStoreTurnDiagnostics_NoCollectorLeavesColumnEmpty guards the other direction: a turn
// with nothing observed must not write a fabricated record.
func TestStoreTurnDiagnostics_NoCollectorLeavesColumnEmpty(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store})

	dr := NewTurnDiagnosticsRecorder("sess-rl", "turn-rl-none", "api")
	dr.AttachRateLimitCollector(llm.NewRateLimitCollector()) // attached but nothing recorded
	pipe.storeTurnDiagnostics(context.Background(), dr)

	var raw string
	if err := store.QueryRowContext(context.Background(),
		`SELECT COALESCE(provider_rate_limit_json, '') FROM turn_diagnostics WHERE turn_id = ?`,
		"turn-rl-none").Scan(&raw); err != nil {
		t.Fatalf("read back: %v", err)
	}
	if raw != "" {
		t.Errorf("an unobserved turn wrote %q; silence must stay silence rather than becoming "+
			"a record that asserts values nobody measured", raw)
	}
}

// A slow balance endpoint must not cost the diagnostics record.
//
// The probe is an external HTTP call that was folded in on the DATABASE WRITE's context. A
// hanging balance endpoint consumed that budget, the following SELECT failed on deadline,
// and because SnapshotForFlush drains the events before the write they were never retried:
// the entire turn_diagnostics row was lost. On the FAILURE path, which is the only path
// this record exists for, and on the one provider that declares a balance_path.
func TestStoreTurnDiagnostics_ASlowBalanceProbeDoesNotCostTheRecord(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store})

	dr := NewTurnDiagnosticsRecorder("sess-rl", "turn-rl-slow", "api")
	dr.AttachRateLimitCollector(recordedObservation(t, 402))

	// A probe that never answers: it burns its entire budget and returns UNKNOWN, which is
	// exactly what a hung balance endpoint does. It records WHY its context ended. The budget
	// clock starts when storeTurnDiagnostics creates the context, before the probe runs, so a
	// duration measured inside the probe can read just under the budget (4.99994s on a CI run,
	// 2026-10-16) even when the deadline is what ended it.
	var probeEnd error
	slowProbe := func(ctx context.Context, _ string) *bool {
		<-ctx.Done()
		probeEnd = ctx.Err()
		return nil
	}

	// Injected on the pipeline, NOT passed to the fold helper directly. The first version of
	// this test called foldRateLimitObservation itself, so the ORDERING inside
	// storeTurnDiagnostics was never exercised and the pre-fix body passed it verbatim: a
	// test for a budget-starvation fix that could not fail. Driving the production entry
	// point is the whole assertion.
	pipe.balanceProbe = slowProbe

	pipe.storeTurnDiagnostics(context.Background(), dr)

	if !errors.Is(probeEnd, context.DeadlineExceeded) {
		t.Fatalf("probe ended with %v, not its deadline, so it did not exhaust its budget and "+
			"this test is not exercising the starvation case", probeEnd)
	}

	var raw string
	if err := store.QueryRowContext(context.Background(),
		`SELECT COALESCE(provider_rate_limit_json, '') FROM turn_diagnostics WHERE turn_id = ?`,
		"turn-rl-slow").Scan(&raw); err != nil {
		t.Fatalf("the diagnostics row is absent after a slow probe: %v", err)
	}
	if raw == "" {
		t.Fatal("provider_rate_limit_json is empty: the observation was dropped because the " +
			"balance probe ate the persistence budget")
	}
}
