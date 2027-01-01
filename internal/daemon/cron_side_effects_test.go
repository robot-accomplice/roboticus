package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/db"
	"roboticus/internal/pipeline/turndiag"
	"roboticus/internal/schedule"
)

// fakeTool exists so the classification can be exercised against declared RISK rather than against
// tool names. Naming send_email in a test would pin the two tools in front of whoever wrote it and
// prove nothing about the tool added next month, which is the defect class this guards.
type fakeTool struct {
	name string
	risk agenttools.RiskLevel
}

func (f fakeTool) Name() string                     { return f.name }
func (f fakeTool) Description() string              { return f.name }
func (f fakeTool) Risk() agenttools.RiskLevel       { return f.risk }
func (f fakeTool) ParameterSchema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (f fakeTool) Execute(_ context.Context, _ string, _ *agenttools.Context) (*agenttools.Result, error) {
	return &agenttools.Result{}, nil
}

func registryWith(tools ...agenttools.Tool) *agenttools.Registry {
	reg := agenttools.NewRegistry()
	for _, t := range tools {
		reg.Register(t)
	}
	return reg
}

// seedTurn creates the session and turn rows tool_calls references. Seeding the real foreign-key
// chain rather than disabling constraints keeps the query under test running against the shape it
// runs against in production, including the join it would need if the lookup ever moved to session
// scope.
func seedTurn(t *testing.T, store *db.Store, ctx context.Context, sessionID, turnID string) {
	t.Helper()
	if _, err := store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key, status, created_at, updated_at)
		 VALUES (?, 'a1', 'k', 'active', datetime('now'), datetime('now'))`, sessionID); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO turns (id, session_id, created_at) VALUES (?, ?, datetime('now'))`,
		turnID, sessionID); err != nil {
		t.Fatalf("seed turn: %v", err)
	}
}

func seedToolCall(t *testing.T, store *db.Store, ctx context.Context, turnID, name, status string) {
	t.Helper()
	if _, err := store.ExecContext(ctx,
		`INSERT INTO tool_calls (id, turn_id, tool_name, input, output, status, created_at)
		 VALUES (?, ?, ?, '{}', 'out', ?, datetime('now'))`,
		db.NewID(), turnID, name, status); err != nil {
		t.Fatalf("seed tool_call: %v", err)
	}
}

func sideEffectDaemon(t *testing.T, tools *agenttools.Registry) (*Daemon, *db.Store, context.Context) {
	t.Helper()
	store, err := db.Open(t.TempDir() + "/se.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return &Daemon{store: store, tools: tools}, store, context.Background()
}

// The set of tools whose success makes a turn unsafe to replay must be DERIVED from the registry,
// not enumerated. A name list would protect the tools present when it was written and silently leave
// every later one exposed -- and plugin tools synced at runtime would never appear in it at all.
func TestSideEffectingToolNames_DerivedFromDeclaredRisk(t *testing.T) {
	reg := registryWith(
		fakeTool{"reads_a_page", agenttools.RiskCaution},
		fakeTool{"pure_calculation", agenttools.RiskSafe},
		fakeTool{"writes_the_world", agenttools.RiskDangerous},
		fakeTool{"a_tool_invented_next_month", agenttools.RiskDangerous},
	)

	got := sideEffectingToolNames(reg)
	want := map[string]bool{"writes_the_world": true, "a_tool_invented_next_month": true}
	if len(got) != len(want) {
		t.Fatalf("got %v, want exactly the RiskDangerous tools %v", got, want)
	}
	for _, n := range got {
		if !want[n] {
			t.Errorf("%q is not RiskDangerous and must not block a retry: over-blocking turns every transient failure into lost work", n)
		}
	}
}

// The whole point: a turn that successfully ran a side-effecting tool and THEN failed must be
// reported as unsafe to replay.
func TestMarkUnsafeToRetry_CommittedSideEffectBlocksTheRetry(t *testing.T) {
	d, store, ctx := sideEffectDaemon(t, registryWith(
		fakeTool{"send_mail", agenttools.RiskDangerous},
		fakeTool{"read_page", agenttools.RiskCaution},
	))
	seedTurn(t, store, ctx, "s1", "turn-1")
	seedToolCall(t, store, ctx, "turn-1", "send_mail", "success")

	runErr := &turndiag.TurnError{SessionID: "s1", TurnID: "turn-1", Err: errors.New("guard tripped")}
	got := d.markUnsafeToRetry(ctx, "digest", runErr)

	if !errors.Is(got, schedule.ErrSideEffectCommitted) {
		t.Fatalf("a committed side effect must block the retry, got %v", got)
	}
	// The original cause has to survive: an operator reading the dead-letter record needs to know
	// WHY the run failed, not only that it was not retried.
	if !strings.Contains(got.Error(), "guard tripped") {
		t.Errorf("the underlying failure was lost: %q", got.Error())
	}
	if !strings.Contains(got.Error(), "send_mail") {
		t.Errorf("the report must name what committed, or the operator cannot tell what to check: %q", got.Error())
	}
}

// A read-only turn that failed committed nothing, so it stays retryable. Blocking here would trade a
// double-send bug for a lost-work bug, which is why the classification has to be right in both
// directions rather than just cautious.
func TestMarkUnsafeToRetry_ReadOnlyToolsStayRetryable(t *testing.T) {
	d, store, ctx := sideEffectDaemon(t, registryWith(
		fakeTool{"send_mail", agenttools.RiskDangerous},
		fakeTool{"read_page", agenttools.RiskCaution},
	))
	seedTurn(t, store, ctx, "s1", "turn-1")
	seedToolCall(t, store, ctx, "turn-1", "read_page", "success")

	got := d.markUnsafeToRetry(ctx, "digest",
		&turndiag.TurnError{SessionID: "s1", TurnID: "turn-1", Err: errors.New("provider timeout")})

	if errors.Is(got, schedule.ErrSideEffectCommitted) {
		t.Error("a turn that only read must stay retryable: retries exist for exactly this failure")
	}
}

// A side-effecting tool that FAILED did not commit anything. Treating an attempted send as a
// completed one would dead-letter every job whose mail bounced, permanently converting a retryable
// delivery failure into manual work.
func TestMarkUnsafeToRetry_AFailedSideEffectingCallIsNotACommit(t *testing.T) {
	d, store, ctx := sideEffectDaemon(t, registryWith(fakeTool{"send_mail", agenttools.RiskDangerous}))
	seedTurn(t, store, ctx, "s1", "turn-1")
	seedToolCall(t, store, ctx, "turn-1", "send_mail", "error")

	got := d.markUnsafeToRetry(ctx, "digest",
		&turndiag.TurnError{SessionID: "s1", TurnID: "turn-1", Err: errors.New("later failure")})

	if errors.Is(got, schedule.ErrSideEffectCommitted) {
		t.Error("the send FAILED; nothing was committed, so the run is still retryable")
	}
}

// A run that failed before a session existed (validation, injection defense, dedup) carries no turn
// identity, and nothing can have been committed by a turn that never started.
func TestMarkUnsafeToRetry_FailureBeforeAnyTurnStaysRetryable(t *testing.T) {
	d, _, ctx := sideEffectDaemon(t, registryWith(fakeTool{"send_mail", agenttools.RiskDangerous}))

	got := d.markUnsafeToRetry(ctx, "digest", errors.New("input validation failed"))

	if errors.Is(got, schedule.ErrSideEffectCommitted) {
		t.Error("no turn ever started; there is nothing that could have been committed")
	}
}

// If the probe itself cannot answer, the answer is UNKNOWN, and unknown must fail CLOSED. An
// unnecessary dead-letter costs the operator one look; a wrong retry costs a second email. This is
// the one place where the asymmetry justifies the more expensive default.
func TestMarkUnsafeToRetry_AnUnanswerableProbeFailsClosed(t *testing.T) {
	d, store, ctx := sideEffectDaemon(t, registryWith(fakeTool{"send_mail", agenttools.RiskDangerous}))
	if _, err := store.ExecContext(ctx, `DROP TABLE tool_calls`); err != nil {
		t.Fatalf("drop tool_calls: %v", err)
	}

	got := d.markUnsafeToRetry(ctx, "digest",
		&turndiag.TurnError{SessionID: "s1", TurnID: "turn-1", Err: errors.New("later failure")})

	if !errors.Is(got, schedule.ErrSideEffectCommitted) {
		t.Error("with no way to tell whether a side effect committed, the run must NOT be replayed")
	}
}
