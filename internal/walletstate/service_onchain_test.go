package walletstate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"roboticus/internal/wallet"
)

// chainRefuses is a PaymentVerifier for a tx the chain does not confirm.
type chainRefuses struct{}

func (chainRefuses) VerifyUSDCTransfer(context.Context, string, string, int64) (wallet.VerifiedTransfer, error) {
	return wallet.VerifiedTransfer{}, fmt.Errorf("%w: transaction did not succeed", wallet.ErrPaymentNotVerified)
}

// askedFor records what the guard asked the chain, and confirms it.
type askedFor struct {
	recipient string
	baseUnits int64
}

func (a *askedFor) VerifyUSDCTransfer(_ context.Context, txHash, recipient string, baseUnits int64) (wallet.VerifiedTransfer, error) {
	a.recipient, a.baseUnits = recipient, baseUnits
	return wallet.VerifiedTransfer{TxHash: txHash, To: recipient, BaseUnits: baseUnits, Confirmations: 3}, nil
}

// C4 (assessment 2026-12-15): a claim that matches the quote proved nothing, because the caller
// writes the claim. Without a chain that confirms the transfer, the request must stay quoted and
// the refusal must say why in the audit row.
func TestPaymentVerifiedNeedsTheChain(t *testing.T) {
	for name, verifier := range map[string]PaymentVerifier{"no verifier configured": nil, "chain does not confirm": chainRefuses{}} {
		t.Run(name, func(t *testing.T) {
			store := walletTestStore(t)
			seedServiceRequestWithStatus(t, store, "req", StatusQuoted)
			_, err := TransitionServiceTask(context.Background(), store, verifier, "req", StatusPaymentVerified, validProof("0x1"))
			if !errors.Is(err, ErrTransitionRefused) {
				t.Fatalf("err = %v, want ErrTransitionRefused", err)
			}
			if got := serviceStatus(t, store, "req"); got != StatusQuoted {
				t.Fatalf("status = %q, want quoted", got)
			}
			if got := eventOutcomes(t, store, "req"); !slices.Equal(got, []string{"refused"}) {
				t.Fatalf("events = %v, want [refused]", got)
			}
		})
	}
}

// The chain is asked about the STORED quote, never the caller's numbers: a caller who claims the
// quoted amount must not be able to steer what the chain is checked for.
func TestPaymentIsCheckedAgainstTheStoredQuote(t *testing.T) {
	store := walletTestStore(t)
	seedServiceRequestWithStatus(t, store, "req", StatusQuoted)
	asked := &askedFor{}
	if _, err := TransitionServiceTask(context.Background(), store, asked, "req", StatusPaymentVerified, validProof("0x1")); err != nil {
		t.Fatalf("transition: %v", err)
	}
	if asked.recipient != "0xrecipient" || asked.baseUnits != 10_000_000 {
		t.Fatalf("chain asked for %q / %d base units, want the quote: 0xrecipient / 10000000", asked.recipient, asked.baseUnits)
	}
	var evidence string
	if err := store.QueryRowContext(context.Background(),
		`SELECT evidence_json FROM service_request_events WHERE request_id = 'req'`).Scan(&evidence); err != nil {
		t.Fatal(err)
	}
	var ev map[string]any
	_ = json.Unmarshal([]byte(evidence), &ev)
	if ev["on_chain"] == nil || !strings.Contains(evidence, `"confirmations":3`) {
		t.Fatalf("audit row lacks the on-chain proof: %s", evidence)
	}
}
