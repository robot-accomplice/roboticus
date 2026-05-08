package pipeline

import (
	"errors"
	"strings"

	"roboticus/internal/core"
)

// FailurePresentationInput carries the diagnostic facts available when a
// terminal pipeline failure has to be explained to the operator.
type FailurePresentationInput struct {
	Err error
}

// UserVisibleFailureMessage converts terminal pipeline failures into concise
// operator-facing text. It intentionally omits raw provider/framework error
// payloads; detailed RCA remains in logs and diagnostics. Keep this as the
// single presentation seam so richer RCA telemetry can feed it without moving
// failure interpretation into channel connectors.
func UserVisibleFailureMessage(err error) string {
	return PresentUserVisibleFailure(FailurePresentationInput{Err: err})
}

// PresentUserVisibleFailure synthesizes the terminal failure explanation for
// user-facing channels from pipeline-owned failure facts.
func PresentUserVisibleFailure(input FailurePresentationInput) string {
	err := input.Err
	if err == nil {
		return ""
	}
	lower := strings.ToLower(err.Error())
	switch {
	case errors.Is(err, core.ErrGuardExhausted):
		return "I hit a runtime guard while trying to complete that turn, so I stopped before sending an unverified answer. Nothing further was completed. The failure has been logged for diagnosis."
	case errors.Is(err, core.ErrCreditExhausted):
		return "I could not complete that turn because the selected provider reported exhausted credits. Nothing further was completed."
	case errors.Is(err, core.ErrRateLimited):
		return "I could not complete that turn because the selected provider or runtime rate-limited the request. Nothing further was completed."
	case errors.Is(err, core.ErrUnauthorized):
		return "I could not complete that turn because the selected provider or integration rejected authentication. Nothing further was completed."
	case strings.Contains(lower, "assistant message with") && strings.Contains(lower, "tool_calls"):
		return "I hit an internal tool-call transcript error while trying to complete that turn. I stopped before sending an unverified answer, and the failure has been logged for diagnosis."
	case strings.Contains(lower, "empty response"):
		return "I could not complete that turn because the model returned an empty response after retries. Nothing further was completed, and the failure has been logged for diagnosis."
	case errors.Is(err, core.ErrLLM):
		return "I could not complete that turn because inference failed before a verified response was produced. Nothing further was completed, and the failure has been logged for diagnosis."
	default:
		return "I could not complete that turn before the runtime stopped it. Nothing further was completed, and the failure has been logged for diagnosis."
	}
}
