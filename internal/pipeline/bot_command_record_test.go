package pipeline

import (
	"context"
	"strings"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/pipeline/botcmd"
	"roboticus/internal/pipeline/inflight"
	"roboticus/internal/pipeline/trace"
	"roboticus/internal/pipeline/turndiag"
	"roboticus/internal/proc"
	"roboticus/internal/testutil"
)

// A bot command is an ANSWERED TURN and must leave the same record behind as any other.
//
// THE DEFECT THIS CLOSES (KOP-143 (#380)): the bot-command fast path stored its record before stage 6 created
// the turn, so pc.turnID was empty and both writers treated that as a reason to give up quietly.
// The trace landed as a pipeline_traces row with no turn_id, owned by no session, unreachable by
// deleteSessionCascade and left to age-based pruning while still appearing in the observability
// trace list. The diagnostics were worse and this is the half the issue did not capture:
// storeTurnDiagnostics returns early when the summary's turn id is empty, so the summary and every
// event the path had just recorded were DISCARDED outright. The path was writing one orphan row and
// no diagnostics at all.
//
// The assertions are on the PERSISTED ROWS rather than on pc.turnID being set, because a turn id in
// memory that never reaches storage is exactly the state that looked fine before.
func TestBotCommand_LeavesATurnRecordThatASessionOwns(t *testing.T) {
	p, pc := newBotCommandFixture(t)

	result, matched := p.handleBotCommand(context.Background(), pc)

	if !matched {
		t.Fatal("the fixture command did not match, so this test would pass vacuously")
	}
	if result == nil {
		t.Fatal("a matched command returned no outcome")
	}
	if pc.turnID == "" {
		t.Fatal("no turn was created for an answered command")
	}
	if !tracePersisted(t, p, pc.turnID) {
		t.Error("the trace is not attributable to a turn, so it is an orphan row no session owns")
	}
	// The diagnostics are the half that was silently dropped. Without this the path recorded a
	// bot_command_handled event into a summary that was then thrown away.
	if !diagnosticsPersisted(t, p, pc.turnID) {
		t.Error("the diagnostics were discarded; storeTurnDiagnostics drops a summary whose turn id is empty")
	}
	// The turn must exist as a row, because that is what makes the trace reachable by
	// deleteSessionCascade rather than surviving until age-based pruning.
	if countRows(t, p, `SELECT COUNT(*) FROM turns WHERE id = ?`, pc.turnID) != 1 {
		t.Error("no turns row links this turn to its session, so the record escapes session cascade deletion")
	}
}

// An UNMATCHED command must not create a turn here. It falls through to the normal path where stage
// 6 creates one, and creating a turn on this branch would orphan it.
func TestBotCommand_UnmatchedInputCreatesNoTurn(t *testing.T) {
	p, pc := newBotCommandFixture(t)
	pc.input.Content = "/definitely-not-a-registered-command"

	if _, matched := p.handleBotCommand(context.Background(), pc); matched {
		t.Fatal("the fixture matched an unregistered command")
	}
	if pc.turnID != "" {
		t.Errorf("a turn was created for an unmatched command (%q); stage 6 owns that, and creating "+
			"one here leaves a turn nothing ever finishes", pc.turnID)
	}
	if countRows(t, p, `SELECT COUNT(*) FROM turns WHERE session_id = ?`, pc.session.ID) != 0 {
		t.Error("an unmatched command wrote a turns row")
	}
}

func newBotCommandFixture(t *testing.T) (*Pipeline, *pipelineContext) {
	t.Helper()
	store := testutil.TempStore(t)
	sess := NewSession(db.NewID(), "agent-botcmd", "botcmd")
	// The turns row carries a foreign key to sessions, so the session must exist in the store for
	// this fixture to exercise the real insert rather than a constraint failure.
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO sessions (id, agent_id, scope_key) VALUES (?, ?, ?)`,
		sess.ID, "agent-botcmd", "botcmd"); err != nil {
		t.Fatalf("seed session: %v", err)
	}

	h := botcmd.NewBotCommandHandler(nil, nil)
	h.Register("fixture", func(_ context.Context, _ string, s *Session) (*botcmd.Reply, error) {
		return &botcmd.Reply{SessionID: s.ID, Content: "handled"}, nil
	})

	p := &Pipeline{store: store, inflight: inflight.Trackers{Tasks: inflight.NewTaskTracker()}, botCmds: h}
	p.settings.SecurityClaim = core.DefaultClaimSecurityConfig()
	pc := &pipelineContext{
		cfg:       Config{ChannelLabel: "test"},
		start:     time.Now(),
		tr:        trace.NewTraceRecorder(),
		dr:        turndiag.NewTurnDiagnosticsRecorder(sess.ID, "", "test"),
		session:   sess,
		procGroup: proc.NewTurnGroup(),
	}
	pc.input.Content = "/fixture"
	pc.isBotCommand = true
	return p, pc
}

func TestBotCommand_ResolvesOperatorAuthorityBeforeDispatch(t *testing.T) {
	p, pc := newBotCommandFixture(t)
	var confirmedID string
	p.botCmds.SetAgencyChat(botcmd.AgencyChat{
		RuleAnswerer: func(_ context.Context, id string, yes bool, _ string) (string, error) {
			if yes {
				confirmedID = id
			}
			return "confirmed " + id, nil
		},
	})
	pc.cfg.AuthorityMode = AuthorityChannel
	pc.session.Authority = core.AuthorityExternal // fresh session before Stage 8
	pc.input.Content = "/confirm-rule f2b4a4dd"
	pc.input.Claim = &ChannelClaimContext{
		SenderID:          "1000000001",
		Platform:          "telegram",
		OperatorSenderIDs: []string{"telegram:1000000001"},
	}

	result, matched := p.handleBotCommand(context.Background(), pc)
	if !matched || result == nil {
		t.Fatalf("expected /confirm-rule to match; matched=%v result=%v", matched, result)
	}
	if confirmedID != "f2b4a4dd" {
		t.Fatalf("operator /confirm-rule was rejected: confirmedID=%q content=%q", confirmedID, result.Content)
	}
}

func TestBotCommand_DoesNotLeakStaleOperatorAuthorityToNonOperator(t *testing.T) {
	p, pc := newBotCommandFixture(t)
	called := false
	p.botCmds.SetAgencyChat(botcmd.AgencyChat{
		RuleAnswerer: func(_ context.Context, id string, _ bool, _ string) (string, error) {
			called = true
			return "confirmed " + id, nil
		},
	})
	pc.cfg.AuthorityMode = AuthorityChannel
	pc.session.Authority = core.AuthorityOperator // stale from an earlier operator turn
	pc.input.Content = "/confirm-rule f2b4a4dd"
	pc.input.Claim = &ChannelClaimContext{
		SenderID:          "9999999999",
		Platform:          "telegram",
		OperatorSenderIDs: []string{"telegram:1000000001"},
	}

	result, matched := p.handleBotCommand(context.Background(), pc)
	if !matched || result == nil {
		t.Fatalf("expected /confirm-rule to match; matched=%v result=%v", matched, result)
	}
	if called {
		t.Fatal("non-operator must not inherit stale Operator authority on a bot command")
	}
	if !strings.Contains(strings.ToLower(result.Content), "operator authority") {
		t.Fatalf("expected operator authority refusal, got %q", result.Content)
	}
}
