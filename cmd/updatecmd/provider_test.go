package updatecmd

import (
	"strings"
	"testing"
)

// The report must surface the actual credit number and serving state — a low
// balance is exactly the signal that decides whether to top off before a soak.
// A test that only checked "no error" could not fail when that number stopped
// appearing, which is the failure that matters.
func TestFormatBalanceReport_DeepSeekShape(t *testing.T) {
	body := []byte(`{
		"is_available": true,
		"balance_infos": [
			{"currency": "USD", "total_balance": "4.02", "granted_balance": "0.00", "topped_up_balance": "4.02"}
		]
	}`)
	out := formatBalanceReport("deepseek", body)

	for _, want := range []string{"deepseek", "Serving     yes", "4.02", "USD"} {
		if !strings.Contains(out, want) {
			t.Fatalf("balance report missing %q, got:\n%s", want, out)
		}
	}
}

// Exhausted credit reports is_available=false; the report must say "no" so the
// operator reads it as "top off now", not as a serving account.
func TestFormatBalanceReport_ExhaustedIsNotServing(t *testing.T) {
	body := []byte(`{"is_available": false, "balance_infos": [{"currency":"USD","total_balance":"0.00","granted_balance":"0.00","topped_up_balance":"0.00"}]}`)
	out := formatBalanceReport("deepseek", body)
	if !strings.Contains(out, "Serving     no") {
		t.Fatalf("exhausted balance should report Serving no, got:\n%s", out)
	}
}

// An unrecognized shape must fall back to the raw body, never a silently-empty
// report — the operator sees ground truth rather than a misleading blank.
func TestFormatBalanceReport_UnknownShapeFallsBackToRaw(t *testing.T) {
	body := []byte(`{"unexpected":"payload"}`)
	out := formatBalanceReport("someprovider", body)
	if !strings.Contains(out, "unrecognized") || !strings.Contains(out, "unexpected") {
		t.Fatalf("unknown shape should fall back to raw body, got:\n%s", out)
	}
}
