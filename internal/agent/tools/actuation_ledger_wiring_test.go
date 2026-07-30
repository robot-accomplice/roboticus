package tools

import (
	"context"
	"path/filepath"
	"testing"

	"roboticus/internal/browser"
	"roboticus/internal/db"
)

// ledgerTestStore opens a REAL store with REAL migrations (090 included). The ledger is the thing
// under test, so it is not faked; only the browser is -- it is the genuinely external system.
func ledgerTestStore(t *testing.T) *db.Store {
	t.Helper()
	store, err := db.Open(filepath.Join(t.TempDir(), "ledger.db"))
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// fakeActuator stands in for the managed browser: the external system, and the only thing faked here.
type fakeActuator struct {
	url     string
	success bool
	errText string
}

func (f *fakeActuator) Start() error          { return nil }
func (f *fakeActuator) CurrentRefs() []string { return []string{"e12"} }
func (f *fakeActuator) CurrentURL() string    { return browser.NormalizeURL(f.url) }
func (f *fakeActuator) Execute(ctx context.Context, a *browser.BrowserAction) browser.ActionResult {
	return browser.ActionResult{
		Action:  a.Kind,
		Success: f.success,
		Error:   f.errText,
	}
}

// The actuation ledger must actually be WRITTEN by the tool that knows the fact.
//
// It shipped built and UNWIRED: migration 090 created the table, RecordActuation/ActuationOutcome/
// SessionActuations existed with full unit tests, and NOT ONE production caller. Two independent RCAs
// found it. A mechanism in the tree that never runs is worse than an absent one -- a future session
// reads the table, the repo and the tests, and reasonably concludes the framework records what it
// actuated. It records nothing.
//
// The seam that kept it unwired was a type mismatch, not a design gap: tools.Context carries
// `Store db.Querier` (the narrow port) while RecordActuation took the concrete *db.Store. The
// chokepoint physically could not call it. RecordActuation uses ONLY ExecContext, which Querier
// already provides, so the port fits.
//
// WHY it must be written, and it is not the guard argument. Gate run 5 proved the fabrication gone
// WITHOUT any completion guard -- the tool-boundary refusals shape it away, and a guard would be the
// thing to cull. The ledger earns its place on step 3 of the workflow: "record the submission --
// external organization, title, URL". Today the agent sources those from its OWN NARRATION, which is exactly how
// run 4 invented "Tech Company Ltd." for a listing it never opened. The ledger is the framework's record
// of what it actually did on the web, so code supplies the fact and the model composes prose around
// something it cannot author.
func TestRunBrowserAction_RecordsAFileAttachInTheLedger(t *testing.T) {
	store := ledgerTestStore(t)
	pageURL := "https://www.example-target.test/en/listings/detail/bce5ae61/"

	tctx := &Context{
		SessionID: "s1",
		Workspace: t.TempDir(),
		Store:     store,
		Browser:   &fakeActuator{url: pageURL, success: true},
	}

	res, early := runBrowserAction(context.Background(), tctx,
		&browser.BrowserAction{Kind: browser.ActionSetFileInput, Ref: "e12"})
	if early != nil {
		t.Fatalf("unexpected early return: %+v", early)
	}
	if !res.Success {
		t.Fatalf("precondition: the fake actuator should have succeeded")
	}

	// The loop must CLOSE: written by the tool, readable by whatever populates the record.
	term, detail, err := db.ActuationOutcome(context.Background(), store, "s1",
		browser.NormalizeURL(pageURL), db.ActuationFileAttach)
	if err != nil {
		t.Fatalf("reading back the ledger: %v", err)
	}
	if term != db.ActuationSuccess {
		t.Errorf("ledger terminal = %q, want %q: set_file_input KNOWS what it did, and if it does not "+
			"write that fact the record step has nothing but the model's narration to draw on (detail=%q)",
			term, db.ActuationSuccess, detail)
	}
}

// A FAILED actuation must be recorded as failed -- never absent, never success. Absence of evidence
// is recorded as absence; that is the ledger's whole contract (ActuationUnverified is the default).
func TestRunBrowserAction_RecordsAFailedAttachAsFailed(t *testing.T) {
	store := ledgerTestStore(t)
	pageURL := "https://www.example-target.test/en/listings/detail/bce5ae61/"

	tctx := &Context{
		SessionID: "s1",
		Workspace: t.TempDir(),
		Store:     store,
		Browser:   &fakeActuator{url: pageURL, success: false, errText: "Node is not a file input element"},
	}

	// A failed action DOES return an early Result carrying Outcome=Failed -- that is the structured
	// outcome path, not an error. What matters is that the ledger was written before it.
	_, early := runBrowserAction(context.Background(), tctx,
		&browser.BrowserAction{Kind: browser.ActionSetFileInput, Ref: "e12"})
	if early == nil || early.Outcome != OutcomeFailed {
		t.Fatalf("a failed actuation must surface a structured failure, got: %+v", early)
	}

	term, detail, err := db.ActuationOutcome(context.Background(), store, "s1",
		browser.NormalizeURL(pageURL), db.ActuationFileAttach)
	if err != nil {
		t.Fatalf("reading back the ledger: %v", err)
	}
	if term != db.ActuationFailed {
		t.Errorf("ledger terminal = %q, want %q: the document attach that started this whole investigation "+
			"failed with exactly this error and was reported as success", term, db.ActuationFailed)
	}
	if detail == "" {
		t.Error("a failed actuation must record WHY: the detail is what a later RCA reads")
	}
}

// A ledger write must never break the actuation. The tool's job is to act; recording is a side
// effect, and a recording failure must not turn a real success into a reported failure.
func TestRunBrowserAction_LedgerFailureDoesNotBreakTheAction(t *testing.T) {
	tctx := &Context{
		SessionID: "s1",
		Workspace: t.TempDir(),
		Store:     nil, // no store: an unmigrated or test instance
		Browser:   &fakeActuator{url: "https://example.com/", success: true},
	}

	res, early := runBrowserAction(context.Background(), tctx,
		&browser.BrowserAction{Kind: browser.ActionSetFileInput, Ref: "e1"})
	if early != nil {
		t.Fatalf("a nil store must not abort the action, got: %+v", early)
	}
	if !res.Success {
		t.Error("a nil store turned a successful actuation into a failure: recording is a side effect")
	}
}

// A non-terminal action (a click, a read) is NOT a ledger event. The ledger records actuations of
// consequence, not every DOM poke -- otherwise it is a duplicate of tool_calls with worse fidelity.
func TestRunBrowserAction_DoesNotLedgerANavigation(t *testing.T) {
	store := ledgerTestStore(t)
	tctx := &Context{
		SessionID: "s1",
		Workspace: t.TempDir(),
		Store:     store,
		Browser:   &fakeActuator{url: "https://example.com/", success: true},
	}
	if _, early := runBrowserAction(context.Background(), tctx,
		&browser.BrowserAction{Kind: browser.ActionNavigate, URL: "https://example.com/"}); early != nil {
		t.Fatalf("unexpected early return: %+v", early)
	}
	rows, err := db.SessionActuations(context.Background(), store, "s1")
	if err != nil {
		t.Fatalf("reading the ledger: %v", err)
	}
	if len(rows) != 0 {
		t.Errorf("a navigation was written to the actuation ledger (%d rows): the ledger is for "+
			"actuations of consequence, not every action", len(rows))
	}
}
