package pipeline

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

// The defect this closes: a session rebuilt after a suspend, restart, or approval had NO record of
// what the agent already did (session_messages holds only user/assistant/system rows), so a resumed
// web workflow re-navigated and re-filled work it had completed. The ledger must name the actions,
// in execution order, and say plainly not to repeat them.
func TestToolWorkLedger_TellsTheAgentWhatItAlreadyDid(t *testing.T) {
	ledger := buildToolWorkLedger([]db.ToolWorkRow{
		{ToolName: "browser_navigate", Input: `{"url":"https://example-target.test/listings/12345"}`, Status: "success"},
		{ToolName: "browser_click", Input: `{"ref":"e12"}`, Status: "success"},
		{ToolName: "browser_type", Input: `{"ref":"e19","text":"Jonathan"}`, Status: "success"},
	})

	if !strings.Contains(ledger, "Do NOT repeat") {
		t.Errorf("the ledger must instruct against redoing the work, got:\n%s", ledger)
	}
	for _, want := range []string{"browser_navigate", "browser_click", "browser_type", "example-target.test/listings/12345", "e12"} {
		if !strings.Contains(ledger, want) {
			t.Errorf("ledger missing %q, got:\n%s", want, ledger)
		}
	}
	// Order carries the meaning: it is how the agent knows where the workflow got to.
	navAt, clickAt := strings.Index(ledger, "browser_navigate"), strings.Index(ledger, "browser_click")
	if navAt > clickAt {
		t.Errorf("actions must stay in execution order, got:\n%s", ledger)
	}
}

// Tool input is arbitrary JSON that routinely carries typed credentials (browser_type's `text`,
// `identity_ref`), file bodies, and message content. The ledger is rendered straight into the model
// prompt, so anything not on the allowlist must never appear -- this is the leak boundary.
func TestToolWorkLedger_NeverLeaksNonAllowlistedArguments(t *testing.T) {
	ledger := buildToolWorkLedger([]db.ToolWorkRow{
		{ToolName: "browser_type", Input: `{"ref":"e19","text":"hunter2","identity_ref":"identity.vendor.password"}`, Status: "success"},
		{ToolName: "send_email", Input: `{"to":"x@y.z","body":"private contents","subject":"secret subject"}`, Status: "success"},
		{ToolName: "write_file", Input: `{"path":"/tmp/a.txt","content":"SECRET PAYLOAD"}`, Status: "success"},
	})
	for _, leaked := range []string{"hunter2", "identity.vendor.password", "private contents", "secret subject", "SECRET PAYLOAD"} {
		if strings.Contains(ledger, leaked) {
			t.Errorf("ledger leaked %q into the prompt:\n%s", leaked, ledger)
		}
	}
	// It must still be USEFUL: the allowlisted identifying args survive.
	for _, want := range []string{"browser_type", "e19", "send_email", "/tmp/a.txt"} {
		if !strings.Contains(ledger, want) {
			t.Errorf("ledger dropped safe identifier %q:\n%s", want, ledger)
		}
	}
}

// A FAILED action must be reported as failed. Rendering it like a success would read as "already
// done" and stop the agent from retrying something that never actually happened.
func TestToolWorkLedger_FailedActionsAreNotReportedAsDone(t *testing.T) {
	ledger := buildToolWorkLedger([]db.ToolWorkRow{
		{ToolName: "browser_click", Input: `{"ref":"e5"}`, Status: "error"},
	})
	if !strings.Contains(ledger, "FAILED") {
		t.Errorf("a failed action must be marked failed, got:\n%s", ledger)
	}
}

// An unbounded ledger would crowd out the turn's real context, but silently dropping actions would
// misreport history as complete. Cap the named lines AND declare the remainder.
func TestToolWorkLedger_IsBoundedAndDeclaresWhatItOmitted(t *testing.T) {
	rows := make([]db.ToolWorkRow, maxLedgerLines+9)
	for i := range rows {
		rows[i] = db.ToolWorkRow{ToolName: "read_file", Input: `{"path":"/tmp/f"}`, Status: "success"}
	}
	ledger := buildToolWorkLedger(rows)
	if lines := strings.Count(ledger, "read_file"); lines != maxLedgerLines {
		t.Errorf("named actions = %d, want the cap %d", lines, maxLedgerLines)
	}
	if !strings.Contains(ledger, "9 earlier actions omitted") {
		t.Errorf("truncation must be declared, not silent, got:\n%s", ledger)
	}
}

// Rendering must be deterministic. Map iteration order varying the prompt would break the stable
// system-prefix the KV cache depends on and make the block unreviewable.
func TestToolWorkLedger_RenderingIsDeterministic(t *testing.T) {
	row := db.ToolWorkRow{ToolName: "browser_click", Input: `{"ref":"e1","selector":"#go","name":"submit","id":"btn"}`, Status: "success"}
	first := buildToolWorkLedger([]db.ToolWorkRow{row})
	for i := 0; i < 20; i++ {
		if got := buildToolWorkLedger([]db.ToolWorkRow{row}); got != first {
			t.Fatalf("ledger rendering varies between runs:\n%s\nvs\n%s", first, got)
		}
	}
}

// 0 means auto (the operator's convention), and a negative is the explicit opt-out. Reading 0
// literally would disable the ledger for every default install, silently restoring the defect.
func TestToolWorkLedger_LimitResolution(t *testing.T) {
	cases := []struct{ configured, want int }{
		{0, core.DefaultToolWorkLedgerEntries},
		{12, 12},
		{-1, 0},
	}
	for _, tc := range cases {
		p := &Pipeline{toolWorkLedgerEntries: tc.configured}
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
		{"browser_type", `{"ref":"e19","text":"Jonathan"}`},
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
	if strings.Contains(ledger, "Jonathan") {
		t.Errorf("typed values must never reach the rebuilt prompt, got:\n%s", ledger)
	}
}

// F-AU-2: the allowlist answers "which argument NAMES may be shown" and says nothing about what a
// permitted VALUE can carry. A URL is the clearest case -- userinfo and presigned signatures are
// credentials sitting in a field the allowlist admits by design, and neither matches the
// keyword-shaped patterns the general redactor looks for.
func TestToolWorkLedger_StripsCredentialsInsideAllowlistedURLs(t *testing.T) {
	ledger := buildToolWorkLedger([]db.ToolWorkRow{
		{ToolName: "http_fetch", Input: `{"url":"https://alice:hunter2@api.example.com/v1/data"}`, Status: "success"},
		{ToolName: "http_fetch", Input: `{"url":"https://s3.example.com/obj?X-Amz-Signature=deadbeefcafe&X-Amz-Expires=900"}`, Status: "success"},
	})
	for _, leaked := range []string{"hunter2", "alice:hunter2", "deadbeefcafe"} {
		if strings.Contains(ledger, leaked) {
			t.Errorf("credential %q survived into the model-facing ledger:\n%s", leaked, ledger)
		}
	}
	// It must stay USEFUL: the host and path are what say which action already happened, and the
	// presence of a query distinguishes two otherwise identical requests.
	if !strings.Contains(ledger, "api.example.com/v1/data") {
		t.Errorf("stripping removed the identity of the action:\n%s", ledger)
	}
	// Keys survive; the web-source fingerprint lowercases, hence the fold.
	if !strings.Contains(strings.ToLower(ledger), "x-amz-signature") {
		t.Errorf("query KEYS should survive (they distinguish requests); only values are secret:\n%s", ledger)
	}
}

// Non-URL allowlisted values are untouched: the sanitizer must be targeted, not a blanket mangler.
func TestToolWorkLedger_LeavesNonURLValuesIntact(t *testing.T) {
	ledger := buildToolWorkLedger([]db.ToolWorkRow{
		{ToolName: "read_file", Input: `{"path":"/tmp/report.md"}`, Status: "success"},
		{ToolName: "browser_click", Input: `{"ref":"e42"}`, Status: "success"},
	})
	for _, want := range []string{"/tmp/report.md", "e42"} {
		if !strings.Contains(ledger, want) {
			t.Errorf("a non-URL allowlisted value was mangled; %q missing:\n%s", want, ledger)
		}
	}
}
