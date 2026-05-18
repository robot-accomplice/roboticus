package pipeline

import (
	"encoding/json"
	"errors"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/voice"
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
		return appendFailureRecommendation(narrative, input.Summary)
	}
	var voiceErr *voice.Error
	if errors.As(err, &voiceErr) && voiceErr != nil {
		switch voiceErr.Class {
		case voice.FailureDisabled:
			return appendFailureRecommendation(voiceDisabledMessage(voiceErr), input.Summary)
		case voice.FailureUnsupported:
			return appendFailureRecommendation("Error: configured voice backend is not supported. Update the voice backend configuration, then retry.", input.Summary)
		case voice.FailureUnavailable:
			return appendFailureRecommendation("Error: configured voice service is unavailable. Check the configured voice executable/model paths, then retry.", input.Summary)
		case voice.FailureInvalidAudio:
			return appendFailureRecommendation("Error: audio input could not be read or converted. Send a supported audio file or voice note, then retry.", input.Summary)
		case voice.FailureLowConfidence:
			return appendFailureRecommendation("Error: speech transcription confidence was too low to safely continue. Retry with clearer audio or lower the configured confidence threshold.", input.Summary)
		case voice.FailureBackendFailed:
			return appendFailureRecommendation("Error: configured voice backend failed. Check the voice backend logs or configuration, then retry.", input.Summary)
		}
	}
	lower := strings.ToLower(err.Error())
	message := ""
	switch {
	case isNoModelConfiguredFailure(lower):
		message = "Error: no usable model is configured. Open the Roboticus Settings page, or run `roboticus config set models.primary <provider/model>`."
	case errors.Is(err, core.ErrGuardExhausted):
		message = "Error: answer could not be verified safely. Nothing further was completed."
	case errors.Is(err, core.ErrCreditExhausted):
		message = "Error: selected model provider is out of credits. Nothing further was completed."
	case errors.Is(err, core.ErrRateLimited):
		message = "Error: selected model provider is temporarily limiting requests. Nothing further was completed."
	case errors.Is(err, core.ErrUnauthorized):
		message = "Error: selected provider or integration rejected access. Nothing further was completed."
	case strings.Contains(lower, "assistant message with") && strings.Contains(lower, "tool_calls"):
		message = "Error: internal tool handoff failed. Nothing further was completed."
	case strings.Contains(lower, "empty response"):
		message = "Error: model returned no answer. Nothing further was completed."
	case strings.Contains(lower, "does not support image content"):
		message = "Error: selected model route does not support image input. Select a vision-capable model route or enable centralized vision preprocessing. Nothing further was completed."
	case errors.Is(err, core.ErrLLM):
		message = "Error: model failed before producing a verified answer. Nothing further was completed."
	default:
		message = "Error: turn could not be completed. Nothing further was completed."
	}
	return appendFailureRecommendation(message, input.Summary)
}

func voiceDisabledMessage(err *voice.Error) string {
	if err == nil || err.Err == nil {
		return "Error: voice is disabled. Enable voice in Roboticus settings or config before sending audio."
	}
	lower := strings.ToLower(err.Err.Error())
	switch {
	case strings.Contains(lower, "input"):
		return "Error: voice input is disabled. Enable voice input in Roboticus settings or config before sending audio."
	case strings.Contains(lower, "output"):
		return "Error: voice output is disabled. Enable voice output in Roboticus settings or config before requesting audio responses."
	default:
		return "Error: voice is disabled. Enable voice in Roboticus settings or config before using audio."
	}
}

func appendFailureRecommendation(message string, summary *TurnDiagnosticSummary) string {
	rec := sanitizedFailureRecommendation(summary)
	if rec == "" {
		return message
	}
	return strings.TrimSpace(message) + " Suggested next step: " + rec
}

func sanitizedFailureRecommendation(summary *TurnDiagnosticSummary) string {
	if summary == nil || strings.TrimSpace(summary.RecommendationsJSON) == "" {
		return ""
	}
	var recs []TurnRecommendation
	if err := json.Unmarshal([]byte(summary.RecommendationsJSON), &recs); err != nil {
		return ""
	}
	for _, rec := range recs {
		text := strings.TrimSpace(rec.UserExplanation)
		if text == "" {
			text = strings.TrimSpace(rec.OperatorExplanation)
		}
		if sanitizedRecommendationText(text) != "" {
			return sanitizedRecommendationText(text)
		}
	}
	return ""
}

func sanitizedRecommendationText(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	lower := strings.ToLower(text)
	for _, rawMarker := range []string{
		"{\"error\"",
		"tool_call_id",
		"tool_call_ids",
		"glob_files:",
		"guard retries exhausted",
		"provider returned",
		"stack trace",
	} {
		if strings.Contains(lower, rawMarker) {
			return ""
		}
	}
	return text
}

func isNoModelConfiguredFailure(lower string) bool {
	return strings.Contains(lower, "no providers available") ||
		strings.Contains(lower, "no provider route available") ||
		strings.Contains(lower, "zero models configured") ||
		strings.Contains(lower, "no models configured") ||
		strings.Contains(lower, "models.primary must be non-empty")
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
