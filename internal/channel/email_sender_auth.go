package channel

import (
	"context"
	"encoding/json"

	"roboticus/internal/core"
	"roboticus/internal/mail"
)

// SetSenderAuth wires inbound sender authentication: the configured authserv-id of the receiving
// provider and the local DKIM verifier. Without it, or with an empty authservID, no inbound
// sender is authenticated.
func (e *EmailAdapter) SetSenderAuth(authservID string, verifier *DKIMVerifier) {
	e.authservID = authservID
	e.dkim = verifier
}

// verifySender runs both sender checks over the raw message and returns the typed verdict. It is
// the only place RawMessage is read. The caller drops RawMessage afterwards: it can hold the
// whole message, so only this verdict, with its header bytes, is kept.
func (e *EmailAdapter) verifySender(ctx context.Context, from string, raw []byte) *core.SenderAuthResult {
	provider := mail.ParseAuthenticationResults(raw, e.authservID)
	local := []DKIMResult{{Status: DKIMNone}}
	if e.dkim != nil {
		local = e.dkim.Verify(ctx, raw)
	}
	verdict := CombineSenderAuth(from, provider, local)
	// DKIMResult holds only strings and bools, so Marshal cannot fail; an empty string would
	// still read as "no local result recorded", never as a pass.
	localJSON, _ := json.Marshal(local)
	return &core.SenderAuthResult{
		Authenticated:    verdict.Authenticated,
		Reason:           verdict.Reason,
		FromDomain:       verdict.FromDomain,
		AuthservID:       e.authservID,
		SPF:              provider.SPF,
		DKIM:             provider.DKIM,
		DMARC:            provider.DMARC,
		HeaderFromDomain: provider.HeaderFromDomain,
		Aligned:          domainsAlign(provider.HeaderFromDomain, verdict.FromDomain),
		Header:           provider.Header,
		LocalDKIM:        string(localJSON),
	}
}
