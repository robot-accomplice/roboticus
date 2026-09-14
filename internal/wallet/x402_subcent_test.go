package wallet

import (
	"strconv"
	"strings"
	"testing"
)

// The gate and the signature disagreed about what a payment is worth.
//
// The budget side quantizes to CENTS (MoneyFromDollars -> math.Round(dollars*100)), so
// anything under half a cent becomes 0. The signing side converts to USDC's SIX decimals
// (math.Round(amount*1e6)), so $0.004 is signed as 4000 base units of real, irreversible,
// on-chain value. With the accounted amount at zero: the per-payment cap passes, the
// hourly and daily totals add zero and never move, the reserve check is handed
// balance.Sub(0), and RecordPayment writes $0.00 into the ledger that exists to make
// money movement auditable.
//
// The result was unbounded autonomous spend at an arbitrary number of sub-cent
// authorizations, with every cap and the ledger reporting zero. The only guard was
// `amount <= 0`. A per-request micropayment API priced in fractions of a cent is the
// design centre of x402, not an exotic input.
//
// The invariant: never sign value the ledger cannot account for.
func TestSubCentPaymentIsRefusedRatherThanSignedAsFree(t *testing.T) {
	for _, amount := range []float64{0.004, 0.001, 0.0049} {
		body := []byte(`{"amount":` + trimFloat(amount) + `,"recipient":"0x1111111111111111111111111111111111111111"}`)
		h := &X402Handler{}
		_, err := h.ParsePaymentRequirements(body)
		if err == nil {
			t.Fatalf("amount %v parsed without error; it accounts as 0 cents but signs as %v base units",
				amount, amount*1e6)
		}
		if !strings.Contains(err.Error(), "cent") {
			t.Fatalf("amount %v refused with an unclear reason: %v", amount, err)
		}
	}
}

// A payment at or above the accounting resolution must still be accepted, or the guard
// would have closed the bypass by disabling the feature.
func TestPaymentAtTheAccountingResolutionIsAccepted(t *testing.T) {
	for _, amount := range []float64{0.01, 0.005, 1.50} {
		body := []byte(`{"amount":` + trimFloat(amount) + `,"recipient":"0x1111111111111111111111111111111111111111"}`)
		h := &X402Handler{}
		if _, err := h.ParsePaymentRequirements(body); err != nil {
			t.Fatalf("amount %v was refused but is accountable: %v", amount, err)
		}
	}
}

func trimFloat(f float64) string {
	return strconv.FormatFloat(f, 'f', -1, 64)
}
