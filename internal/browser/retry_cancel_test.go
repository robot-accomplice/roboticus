package browser

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

// RETRY-1: an approval-gated, side-effecting actuation kind must NEVER be classed idempotent, or
// the socket-recovery retry in Execute re-runs it below the approval layer -- a double-submit the
// model never chose. evaluate is the sharp case: arbitrary JS can submit a form or POST.
func TestIsIdempotent_ExcludesActuationKinds(t *testing.T) {
	for _, k := range []ActionKind{ActionEvaluate, ActionClick, ActionType, ActionSetFileInput, ActionClearCookies} {
		if isIdempotent(k) {
			t.Errorf("%s is actuation (isActuationKind=%v) and must not be retry-idempotent", k, isActuationKind(k))
		}
		// Cross-check the two classifications agree: everything actuation is non-idempotent.
		if isActuationKind(k) && isIdempotent(k) {
			t.Errorf("%s: isActuationKind and isIdempotent disagree", k)
		}
	}
	// Read/observe kinds stay replay-safe.
	for _, k := range []ActionKind{ActionNavigate, ActionReadPage, ActionScreenshot, ActionGetCookies} {
		if !isIdempotent(k) {
			t.Errorf("%s is read/observe and should remain idempotent", k)
		}
	}
}

// CANCEL-1: a CDP command delivered to Chrome but cancelled/timed-out before its response is a
// distinct state (ErrSentUnconfirmed) from a never-sent failure -- it MAY have actuated. The
// sentinel must survive wrapping so the click layer can detect it with errors.Is and tell the
// model to re-read instead of re-submitting.
func TestErrSentUnconfirmed_SurvivesWrapping(t *testing.T) {
	wrapped := fmt.Errorf("cdp command %q: %w: %w", "Input.dispatchMouseEvent", ErrSentUnconfirmed, context.Canceled)
	if !errors.Is(wrapped, ErrSentUnconfirmed) {
		t.Error("wrapped error must still match ErrSentUnconfirmed")
	}
	if !errors.Is(wrapped, context.Canceled) {
		t.Error("wrapped error must still expose the underlying cancellation")
	}
	plain := errors.New("stale ref")
	if errors.Is(plain, ErrSentUnconfirmed) {
		t.Error("an unrelated error must not match ErrSentUnconfirmed")
	}
}
