package pipeline

import "testing"

// KOP-57 / F28: on a slow local route every guard retry is a full re-inference
// that serializes behind one model slot, so each rejection roughly doubles the
// turn's wall time and can wedge the host. A local route must never re-run the
// model for a guard; a cloud route keeps the bounded default. Exhaustion must
// deliver the model's content, not an error, or the zero-retry cap would cost
// the user the answer.
func TestLiveGuardRetryPolicy_LocalRouteNeverReRunsTheModel(t *testing.T) {
	local := liveGuardRetryPolicy(true)
	if local.MaxRetries != 0 {
		t.Fatalf("local route MaxRetries = %d, want 0: a guard retry re-runs a slow single-slot model", local.MaxRetries)
	}
	if local.ErrorOnExhaust {
		t.Fatal("local route ErrorOnExhaust = true: zero retries would turn every guard rejection into a failed turn")
	}

	cloud := liveGuardRetryPolicy(false)
	if want := DefaultRetryPolicy().MaxRetries; cloud.MaxRetries != want {
		t.Fatalf("cloud route MaxRetries = %d, want the bounded default %d", cloud.MaxRetries, want)
	}
	if cloud.ErrorOnExhaust {
		t.Fatal("cloud route ErrorOnExhaust = true: exhaustion must deliver the model's content")
	}
}
