package pipeline

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/pipeline/turnpolicy"
	"roboticus/internal/pipeline/turnsettings"
	"roboticus/internal/pipeline/workledger"
)

// RECORDED (suite at c914f0db, long_mixed_topic_continuity, session e9e6bcb9): the roadmap search,
// exact recorded input and output. pipeline/workledger holds the full recorded enumeration set.
var recordedRoadmapSearch = db.ToolWorkRow{ToolName: "glob_files", Status: "success",
	Input:  `{"pattern": "**/*roadmap*", "limit": 10, "path": "/Users/operator/code/outrider/kopos-engine/docs"}`,
	Output: "../../../../../code/outrider/kopos-engine/docs/architext/data/roadmap.json\n../../../../../code/outrider/kopos-engine/docs/parity-forensics/v1.0.7-roadmap.md"}

// 0 means auto (the operator's convention), and a negative is the explicit opt-out. Reading 0
// literally would disable the ledger for every default install, silently restoring the defect.
func TestToolWorkLedger_LimitResolution(t *testing.T) {
	cases := []struct{ configured, want int }{
		{0, core.DefaultToolWorkLedgerEntries},
		{12, 12},
		{-1, 0},
	}
	for _, tc := range cases {
		p := &Pipeline{settings: turnsettings.Settings{ToolWorkLedgerEntries: tc.configured}}
		if got := p.toolWorkLedgerLimit(); got != tc.want {
			t.Errorf("toolWorkLedgerLimit(%d) = %d, want %d", tc.configured, got, tc.want)
		}
	}
}

// The DEFECT, end to end: a session rebuilt from the store used to carry no record of any action
// the agent had taken, because session_messages holds only user/assistant/system rows. A turn
// resumed after a suspend, restart, or approval therefore restarted the workflow. Rebuilding a real
// session from a real store must now surface the durable tool_calls record.
func TestLoadSession_RestoresPriorToolWorkFromTheDurableRecord(t *testing.T) {
	store, err := db.Open(t.TempDir() + "/work.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = store.Close() }()
	ctx := context.Background()

	const sid, tid = "sess-resume", "turn-1"
	if _, err := store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key, status, created_at, updated_at)
		 VALUES (?, 'a', 'telegram:42', 'active', datetime('now'), datetime('now'))`, sid); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO turns (id, session_id, created_at) VALUES (?, ?, datetime('now'))`, tid, sid); err != nil {
		t.Fatalf("seed turn: %v", err)
	}
	// The agent did real work: it navigated to a listing and typed a value into a field. Only the
	// tool_calls rows record that; nothing lands in session_messages.
	for i, tc := range []struct{ name, input string }{
		{"browser_navigate", `{"url":"https://example-target.test/listings/98765"}`},
		{"browser_type", `{"ref":"e19","text":"Jordan"}`},
	} {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO tool_calls (id, turn_id, tool_name, input, status, created_at)
			 VALUES (?, ?, ?, ?, 'success', datetime('now', ?))`,
			db.NewID(), tid, tc.name, tc.input, fmt.Sprintf("+%d seconds", i)); err != nil {
			t.Fatalf("seed tool call: %v", err)
		}
	}

	p := &Pipeline{store: store}
	sess, err := p.loadSession(ctx, Input{SessionID: sid, AgentID: "a"})
	if err != nil {
		t.Fatalf("loadSession: %v", err)
	}

	ledger := sess.PriorToolWorkSummary()
	if ledger == "" {
		t.Fatal("a rebuilt session must carry the record of work already done, or the resumed turn restarts the workflow")
	}
	if !strings.Contains(ledger, "example-target.test/listings/98765") || !strings.Contains(ledger, "browser_type") {
		t.Errorf("ledger must name the real prior actions, got:\n%s", ledger)
	}
	if strings.Contains(ledger, "Jordan") {
		t.Errorf("typed values must never reach the rebuilt prompt, got:\n%s", ledger)
	}
}

// The findings must also reach the model AFTER the question on a turn that refers back. Replay of
// the recorded final request (session e9e6bcb9): as recorded 0/6 named a roadmap file; with the
// findings in the ledger, in front of the question, still 0/6; with them as a note after the question
// 6/6, and 6/6 with both. The same placement rule as the session-names note.
func TestFindingsNote_OnlyAfterARefersBackTurn(t *testing.T) {
	findings := workledger.Findings([]db.ToolWorkRow{recordedRoadmapSearch})
	if len(findings) != 1 {
		t.Fatalf("findings = %d, want 1 (the roadmap search found files): %q", len(findings), findings)
	}
	const back = "Return to the original topic. What did we narrow the Roboticus technical-debt discussion down to, what docs/filesystem tool-backed facts interrupted us, and how should those facts affect the recommendation?"
	note := findingsNote(findings, back)
	for _, want := range []string{"[Observed earlier in this session, with tools]", "roadmap.json", "v1.0.7-roadmap.md", "pattern=**/*roadmap*"} {
		if !strings.Contains(note, want) {
			t.Errorf("note lacks %q:\n%s", want, note)
		}
	}
	for _, p := range []string{
		"What would a regression look like?",
		"Before the final question, answer with only READY if you still know the original narrowed topic.",
	} {
		if got := findingsNote(findings, p); got != "" {
			t.Errorf("a turn that does not refer back (or is literal-only) got a findings note for %q", p)
		}
	}
}

// The pipeline renders the note from the session's findings every turn, and clears it otherwise.
func TestPrepareForInference_SetsAndClearsTheFindingsNote(t *testing.T) {
	p := New(PipelineDeps{})
	s := NewSession("s-findings", "a1", "TestBot")
	s.SetPriorFindings(workledger.Findings([]db.ToolWorkRow{recordedRoadmapSearch}))
	s.AddUserMessage("Return to the original topic. What docs facts interrupted us?")
	p.PrepareForInference(t.Context(), s, 1, turnpolicy.TurnEnvelopePolicy{})
	if !strings.Contains(s.SessionFindingsNote(), "v1.0.7-roadmap.md") {
		t.Fatalf("refer-back turn lacks the findings note: %q", s.SessionFindingsNote())
	}
	s.AddAssistantMessage("ok", nil)
	s.AddUserMessage("What would a regression look like?")
	p.PrepareForInference(t.Context(), s, 1, turnpolicy.TurnEnvelopePolicy{})
	if s.SessionFindingsNote() != "" {
		t.Fatalf("a turn that does not refer back kept the note: %q", s.SessionFindingsNote())
	}
}

// Through the real store: a rebuilt session carries the findings of its recorded enumerations.
func TestLoadSession_RestoresFindingsFromTheDurableRecord(t *testing.T) {
	store, err := db.Open(t.TempDir() + "/work.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = store.Close() }()
	ctx := context.Background()
	const sid, tid = "sess-findings", "turn-1"
	if _, err := store.ExecContext(ctx, `INSERT INTO sessions (id, agent_id, scope_key, status, created_at, updated_at)
		 VALUES (?, 'a', 'api:1', 'active', datetime('now'), datetime('now'))`, sid); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ExecContext(ctx, `INSERT INTO turns (id, session_id, created_at) VALUES (?, ?, datetime('now'))`, tid, sid); err != nil {
		t.Fatal(err)
	}
	r := recordedRoadmapSearch
	if _, err := store.ExecContext(ctx, `INSERT INTO tool_calls (id, turn_id, tool_name, input, output, status, created_at)
		 VALUES (?, ?, ?, ?, ?, 'success', datetime('now'))`, db.NewID(), tid, r.ToolName, r.Input, r.Output); err != nil {
		t.Fatal(err)
	}
	sess, err := (&Pipeline{store: store}).loadSession(ctx, Input{SessionID: sid, AgentID: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(sess.PriorFindings(), "\n"); !strings.Contains(got, "v1.0.7-roadmap.md") {
		t.Fatalf("restored findings lack the recorded result: %q", got)
	}
}
