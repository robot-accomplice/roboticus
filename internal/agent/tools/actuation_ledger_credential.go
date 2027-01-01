package tools

import (
	"context"

	"github.com/rs/zerolog/log"

	"roboticus/internal/browser"
	"roboticus/internal/db"
)

// recordCredentialFill writes the ledger row for an attempt to type an operator credential
// into a page. It records ATTEMPTS, not successes.
//
// It first recorded only the success path, which inverted Rule 13 at the exact surface this
// release exists to protect: when the origin gate FIRED -- when a page tried to receive the
// operator's password -- nothing durable was written, so the only credential fill with any
// recorded state was the one where nothing went wrong.
//
// destinationOrigin is passed in rather than read from Browser.CurrentURL, because that is
// the cached value the gate itself had to stop trusting: it is only updated by
// agent-initiated navigation, so a self-redirecting page would make the audit row name the
// wrong destination. An audit record that can be wrong is worse than none.
//
// It records the destination and the verdict, never the value, and takes no screenshot
// receipt: a receipt of a login form is a picture of the secret being entered.
func recordCredentialFill(ctx context.Context, tctx *Context, destinationOrigin string, terminal db.ActuationTerminal, detail string) {
	if tctx == nil || tctx.Store == nil {
		return
	}
	if destinationOrigin == "" || tctx.SessionID == "" {
		return // no honest key; record nothing rather than a wrong row
	}
	if err := db.RecordActuation(ctx, tctx.Store, tctx.SessionID, destinationOrigin,
		db.ActuationCredentialFill, terminal, detail); err != nil {
		// Do NOT discard this. A dropped audit write on the credential path is the
		// difference between a root-causable disclosure and an unexplainable one.
		log.Warn().Err(err).Str("origin", destinationOrigin).Msg("could not record the credential-fill actuation")
	}
}

// credentialFillTerminal maps a browser verdict onto the ledger's terminal states, keeping
// "we hold no proof it succeeded" distinct from "it failed".
func credentialFillTerminal(res browser.ActionResult) (db.ActuationTerminal, string) {
	switch {
	case res.Unconfirmed:
		return db.ActuationUnverified, res.Error
	case !res.Success:
		return db.ActuationFailed, res.Error
	default:
		return db.ActuationSuccess, ""
	}
}
