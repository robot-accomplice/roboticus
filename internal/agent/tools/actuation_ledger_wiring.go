// Code organization: the actuation ledger's write side, split from browser_native.go (~500-line cap).
package tools

import (
	"context"

	"roboticus/internal/browser"
	"roboticus/internal/db"
)

// ledgerKinds maps a browser action to the ledger kind it terminally represents.
//
// ONLY actions whose consequence the framework can KNOW are here. set_file_input knows what it is: it
// hands a file to a page input and the browser reports whether that landed. A click does not qualify --
// a click is a click, and knowing one submitted a form needs a DOM check (the target is type=submit, or
// a submit event fired) that does not exist yet; recording clicks as ActuationFormSubmit would be the
// framework asserting something it never verified, which is the exact failure the ledger exists to end.
//
// db.ActuationRecordWrite has been REMOVED from the schema: "an entry was
// written to an external record of consequence" is a WORKFLOW concept, not a browser one. Nothing at
// this layer can detect it, so it could never be written, and a kind that can never be written is a
// gated empty seam in a table.
var ledgerKinds = map[browser.ActionKind]db.ActuationKind{
	browser.ActionSetFileInput: db.ActuationFileAttach,
}

// recordActuationOutcome writes what the framework KNOWS about a terminal actuation, keyed on the page.
//
// This is the ledger's only production writer, and it exists because step 3 of a web workflow ("record
// what you applied to -- external organization, title, URL") otherwise sources its facts from the agent's own
// narration. That is precisely how a run invented "Tech Company Ltd." for a listing it never opened. With
// the ledger written, code holds the fact and the model composes prose around something it cannot
// author.
//
// It is a SIDE EFFECT and never affects the action: any failure here is swallowed. The tool's job is to
// act; a recording problem must not turn a real success into a reported failure. The nil-store path is
// normal (an unmigrated instance, a test), not an error -- and a typed-nil *db.Store arriving through
// the db.Querier port is caught by the store's own nil guards rather than panicking here.
func recordActuationOutcome(ctx context.Context, tctx *Context, action *browser.BrowserAction, res browser.ActionResult) {
	if tctx == nil || tctx.Store == nil || tctx.Browser == nil || action == nil {
		return
	}
	kind, ok := ledgerKinds[action.Kind]
	if !ok {
		return // not a terminal actuation: the ledger is not a duplicate of tool_calls
	}
	pageKey := tctx.Browser.CurrentURL()
	if pageKey == "" || tctx.SessionID == "" {
		return // no page identity means no honest key; record nothing rather than a wrong row
	}

	// Absence of evidence is recorded as absence: only the browser's own verdict sets this, never a
	// model claim. A failure records WHY -- the detail is what a later RCA reads. A delivered-but-
	// unconfirmed actuation (CANCEL-1) is recorded as UNVERIFIED, not failed: "we hold no proof it
	// succeeded" is the honest terminal state for an action that may have landed, and recording it
	// as failed would assert the opposite of what happened.
	terminal, detail := db.ActuationSuccess, ""
	switch {
	case res.Unconfirmed:
		terminal, detail = db.ActuationUnverified, res.Error
	case !res.Success:
		terminal, detail = db.ActuationFailed, res.Error
	}
	_ = db.RecordActuation(ctx, tctx.Store, tctx.SessionID, pageKey, kind, terminal, detail)
}
