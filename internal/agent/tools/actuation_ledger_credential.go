package tools

import (
	"context"

	"kopos/internal/browser"
	"kopos/internal/db"
)

// recordCredentialFill writes the ledger row for an operator credential typed into a page.
//
// It is separate from recordActuationOutcome's ledgerKinds table because credential-ness is
// not a property of browser.ActionType -- an ordinary text fill is not a terminal actuation
// and adding ActionType to that table would make the ledger a duplicate of tool_calls. Only
// the credential branch knows this fill disclosed a secret to an origin.
//
// It records the DESTINATION and the browser's own verdict. It never records the value, and
// it deliberately takes no screenshot receipt: a receipt of a login form is a picture of the
// secret being entered, and the file-input tool already refuses to upload receipts for
// exactly that reason.
func recordCredentialFill(ctx context.Context, tctx *Context, res browser.ActionResult) {
	if tctx == nil || tctx.Store == nil || tctx.Browser == nil {
		return
	}
	pageKey := tctx.Browser.CurrentURL()
	if pageKey == "" || tctx.SessionID == "" {
		return // no page identity means no honest key; record nothing rather than a wrong row
	}
	terminal, detail := db.ActuationSuccess, ""
	switch {
	case res.Unconfirmed:
		terminal, detail = db.ActuationUnverified, res.Error
	case !res.Success:
		terminal, detail = db.ActuationFailed, res.Error
	}
	_ = db.RecordActuation(ctx, tctx.Store, tctx.SessionID, pageKey, db.ActuationCredentialFill, terminal, detail)
}
