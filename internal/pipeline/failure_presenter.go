package pipeline

import (
	"errors"
	"strings"

	"roboticus/internal/core"
)

// FailurePresentationInput carries the diagnostic facts available when a
// terminal pipeline failure has to be explained to the operator.
type FailurePresentationInput struct {
	Err     error
	Summary *TurnDiagnosticSummary
	Events  []TurnDiagnosticEvent
}

// TerminalFailure carries the terminal error plus the diagnostics captured for
// the turn that failed. It keeps normal errors.Is / errors.As behavior through
// Unwrap while preserving the RCA facts needed for user-facing synthesis.
type TerminalFailure struct {
	Err     error
	Summary TurnDiagnosticSummary
	Events  []TurnDiagnosticEvent
}

func NewTerminalFailure(err error, summary TurnDiagnosticSummary, events []TurnDiagnosticEvent) *TerminalFailure {
	return &TerminalFailure{
		Err:     err,
		Summary: summary,
		Events:  append([]TurnDiagnosticEvent(nil), events...),
	}
}

func (e *TerminalFailure) Error() string {
	if e == nil || e.Err == nil {
		return ""
	}
	return e.Err.Error()
}

func (e *TerminalFailure) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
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
	var terminal *TerminalFailure
	if errors.As(err, &terminal) && terminal != nil {
		err = terminal.Err
		if input.Summary == nil {
			input.Summary = &terminal.Summary
		}
		if len(input.Events) == 0 {
			input.Events = terminal.Events
		}
	}
	if narrative := sanitizedFailureNarrative(input.Summary); narrative != "" {
		return narrative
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

func sanitizedFailureNarrative(summary *TurnDiagnosticSummary) string {
	if summary == nil {
		return ""
	}
	narrative := strings.TrimSpace(summary.UserNarrative)
	if narrative == "" || needsDerivedNarrative(narrative) {
		return ""
	}
	lower := strings.ToLower(narrative)
	for _, rawMarker := range []string{
		"{\"error\"",
		"tool_call_id",
		"tool_call_ids",
		"glob_files:",
		"guard retries exhausted",
		"provider returned",
		"provider moonshot",
		"provider openrouter",
		"provider ollama",
		"stack trace",
	} {
		if strings.Contains(lower, rawMarker) {
			return ""
		}
	}
	if strings.Contains(lower, "turn diagnostics active") {
		return ""
	}
	if !strings.Contains(lower, "nothing further was completed") &&
		!strings.Contains(lower, "no further action was completed") {
		narrative += " Nothing further was completed."
	}
	return narrative
}
