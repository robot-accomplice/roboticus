package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline/turndiag"
	"roboticus/internal/voice"
)

// FailurePresentationInput carries the diagnostic facts available when a
// terminal pipeline failure has to be explained to the operator.
type FailurePresentationInput struct {
	Err     error
	Summary *turndiag.TurnDiagnosticSummary
	Events  []turndiag.TurnDiagnosticEvent
}

// TerminalFailure carries the terminal error plus the diagnostics captured for
// the turn that failed. It keeps normal errors.Is / errors.As behavior through
// Unwrap while preserving the RCA facts needed for user-facing synthesis.
type TerminalFailure struct {
	Err     error
	Summary turndiag.TurnDiagnosticSummary
	Events  []turndiag.TurnDiagnosticEvent
}

func NewTerminalFailure(err error, summary turndiag.TurnDiagnosticSummary, events []turndiag.TurnDiagnosticEvent) *TerminalFailure {
	return &TerminalFailure{
		Err:     err,
		Summary: summary,
		Events:  append([]turndiag.TurnDiagnosticEvent(nil), events...),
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

// FinalRoute names the route that served the failed turn the SAME way a successful turn names it
// (provider/model), reusing the diagnostics' own naming so the two cannot drift apart.
//
// A caller that reported the bare model here made a failed LOCAL turn look like it had left the
// local route: the local-sidecar soak decides "served locally" by matching the provider in that
// field, so a bare model reads as a cloud/Ollama leak and accuses the wrong subsystem. Empty when
// no route is recorded, so an unknown route stays unknown rather than becoming prose.
func (e *TerminalFailure) FinalRoute() string {
	if e == nil {
		return ""
	}
	if strings.TrimSpace(e.Summary.FinalProvider) == "" && strings.TrimSpace(e.Summary.FinalModel) == "" {
		return ""
	}
	return turndiag.DiagnosticFinalRoute(e.Summary, nil)
}

// ContentOriginFrameworkFailureNotice marks a turn whose assistant content was
// written by this presenter rather than produced by the model. It travels with the
// turn so a consumer can tell the two apart WITHOUT pattern-matching the prose.
//
// WHY THIS EXISTS (KOP-189 (#437)). The presenter's messages are persisted and returned in the
// same `content` field a model answer occupies, and nothing distinguished them. The
// v1.7.0 Gate 3 run scored 18 of 151 assistant messages (12%) that were presenter
// output as if the model had said them: a turn that TIMED OUT was reported as
// "benchmark-threshold recall did not preserve the committed 0.50 pass floor",
// because the recall check searched the timeout notice for "0.50" and found none.
//
// The failure mode is not only misleading diagnoses. Any check phrased as an absence
// ("contains no stale claim", "contains no foreign identity") passes trivially on a
// notice that contains none of the forbidden tokens, so a gate can go GREEN on text
// the model never produced. Marking the turn is what lets a consumer refuse to grade
// it at all.
const ContentOriginFrameworkFailureNotice = "framework_failure_notice"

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
			return appendFailureRecommendation("We can't use the configured voice backend: it isn't supported. Update the voice backend configuration, then try again.", input.Summary)
		case voice.FailureUnavailable:
			return appendFailureRecommendation("We couldn't reach the configured voice service. Check the voice executable and model paths, then try again.", input.Summary)
		case voice.FailureInvalidAudio:
			return appendFailureRecommendation("We couldn't read or convert that audio. Send a supported audio file or voice note, then try again.", input.Summary)
		case voice.FailureLowConfidence:
			return appendFailureRecommendation("We weren't confident enough in the transcription to continue safely. Try again with clearer audio, or lower the configured confidence threshold.", input.Summary)
		case voice.FailureBackendFailed:
			return appendFailureRecommendation("The configured voice backend failed. Check its logs or configuration, then try again.", input.Summary)
		}
	}
	lower := strings.ToLower(err.Error())
	breakerProvider := breakerOpenBlockedTurnProvider(input.Summary, input.Events)
	message := ""
	switch {
	case errors.Is(err, context.Canceled):
		// Something stopped the turn, for example a restart that drained in-flight turns.
		// It ranks first: no other classification is the cause when the turn was cancelled,
		// and the ErrLLM line below blamed the model for it (loyd RCA, 2026-11-24).
		message = "This request was stopped before it finished, for example by a restart. Nothing is wrong with the request. Send it again."
	case isNoModelConfiguredFailure(lower):
		message = "We don't have a usable model configured yet. Open the Roboticus Settings page, or run `roboticus config set models.primary <provider/model>`."
	case breakerProvider != "":
		// Distinct from the generic provider-degradation line below: the turn's
		// only route was blocked by an OPEN circuit breaker with no model attempt
		// actually running. On a cloud-disabled local-only box this is the
		// stuck-breaker outage — naming it (and the recovery) is far more honest
		// than "providers unreachable (network or credit limits)", which it isn't.
		message = fmt.Sprintf("The model route (%s) was temporarily blocked by its circuit breaker: it tripped after recent errors, often a slow local model load, and hadn't cleared yet. It recovers automatically once the model is healthy again, so try again in a moment. If it persists, run `roboticus circuit reset %s`.", breakerProvider, breakerProvider)
	case strings.Contains(lower, "sqlite_busy") || strings.Contains(lower, "database is locked"):
		// Transient single-writer contention (e.g. a maintenance hygiene run
		// holding the WAL writer), not a failure of the request. Name the real,
		// temporary cause and invite a resend instead of the generic message,
		// which reads as the request itself failing.
		message = "The system was briefly busy writing to its local store and couldn't process this just now. Please resend in a moment. This is temporary contention, not your request."
	case modelsIgnoredRequiredToolDuringTurn(input.Events) &&
		(errors.Is(err, core.ErrGuardExhausted) || errors.Is(err, core.ErrLLM) || strings.Contains(lower, "empty response")):
		// The turn needed a tool action and the model answered without calling a
		// tool. State only that. The harness does not know that another, better
		// model exists: on loyd (2026-11-18) only one model was present, and the
		// old text claimed "our usual tool-capable model is unavailable".
		message = "We couldn't do this: it needs a tool action, and the model answered without calling a tool. Try again, or ask for the specific action you want."
	case timeoutOnlyDegradation(input.Events) &&
		(errors.Is(err, core.ErrGuardExhausted) || errors.Is(err, core.ErrLLM) || strings.Contains(lower, "empty response")):
		// The degradation was purely inference TIMEOUTS, not a network/credit outage:
		// the local model took longer than its deadline. Two honest, NON-dead-end forms
		// (operator UX spec — never a canned "couldn't finish, oh well"):
		if llm.BundledChatSidecarLoading() {
			// Cold start: the bundled model is still loading into memory after a
			// (re)start/upgrade (llama-server /health is 503 "loading"). A slow first
			// turn against a cold model is not a failure — say it's warming up.
			message = "The local model is still starting up: it's loading into memory after a restart, and the first response is slow until that finishes. Your request is fine: give it a few seconds and send it again."
		} else {
			// Genuine per-turn speed limit on the local model. Attribute it precisely
			// (not "network or credit limits", not "try again in a moment") and give a
			// concrete next step — speed — rather than a dead end.
			//
			// The remedy depends on what is ACTUALLY serving, so ask (KOP-190 (#438)). This
			// previously asserted "runs on CPU today" unconditionally and advised
			// enabling GPU offload. On macOS the bundled binary is Metal-accelerated,
			// so that told users a false fact about their own machine and sent them to
			// switch on something already on, at the moment they were least patient.
			message = "The model took longer to respond than the current per-turn time limit allows" +
				turnElapsedSuffix(input.Summary) +
				". That's a local-model speed limit on our side, not a problem with your request, and not a network or billing issue. " +
				localSpeedRemedy(llm.ActiveChatHostBackend()) +
				" Your request was understood; it just needs the model fast enough to answer within the limit."
		}
	case providerDegradationDuringTurn(input.Events) &&
		(errors.Is(err, core.ErrGuardExhausted) || errors.Is(err, core.ErrLLM) || strings.Contains(lower, "empty response")):
		// Fail loud with the real cause: the capable model providers were
		// unreachable this turn (network/credit/circuit), so inference fell back to
		// a limited model that could not complete the request. Saying so is the
		// honest alternative to a generic "couldn't get a confident answer" — which
		// reads as the model's judgment — or to delivering a weak fallback's
		// fabrication. This is a temporary provider condition, not the request.
		message = "We couldn't get a reliable answer for this: our usual model providers were unreachable just now (network or credit limits), so the request couldn't be completed. This is a temporary provider issue, not your request; try again in a moment."
	case errors.Is(err, core.ErrGuardExhausted):
		message = framedAttempt(input.Summary, "couldn't get an answer we were confident enough to send.")
	case errors.Is(err, core.ErrCreditExhausted):
		message = "We couldn't run this because the selected model provider is out of credits. Add credits or switch to another provider, then try again."
	case errors.Is(err, core.ErrRateLimited):
		message = "The selected model provider is temporarily limiting our requests. Give it a moment, then try again."
	case errors.Is(err, core.ErrUnauthorized):
		message = "The selected provider rejected our access. Check the API key or credentials, then try again."
	case strings.Contains(lower, "assistant message with") && strings.Contains(lower, "tool_calls"):
		message = "We ran into a problem coordinating a tool and couldn't finish this request."
	case strings.Contains(lower, "empty response"):
		message = framedAttempt(input.Summary, "didn't get any response back from the model.")
	case strings.Contains(lower, "does not support image content"):
		message = "The selected model can't read images. Switch to a vision-capable model, or turn on image preprocessing, then try again."
	case errors.Is(err, core.ErrContextCapacity):
		// Attribute the failure to its actual source. This case must rank above
		// the generic ErrLLM case, which the context-capacity error is wrapped
		// in. We know the request overflowed the model's context window, so we
		// say so instead of a generic failure.
		message = "This request exceeded the selected model's context window: the system prompt, memory, tools, and conversation together were too large to fit. Trim the conversation or memory, switch to a model with a larger context window, or (if you're on the bundled local model) raise `models.local_chat_host.ctx_size` (its window is auto-sized to your RAM and can be small on a sub-16 GB host) or free up RAM, then try again."
	case errors.Is(err, core.ErrLLM):
		// Generic, unclassified model-layer error reached AFTER the routing/fallback and
		// retry machinery already tried and failed. Do not emit a content-free, model-
		// blaming dead-end ("no meaningful response"): name it honestly as our-side and
		// recoverable, with a concrete next step, same bar as every other case here.
		message = framedAttempt(input.Summary, "ran into an unexpected model error with no specific cause we could identify. This is on our side, not your request, so send it again. If it keeps happening, check the logs or switch `models.primary`, since the configured model may be failing to respond cleanly.")
	default:
		// Truly unclassified error: still not a flat dead-end. Say it's unexpected and
		// give a next step (resend, then logs for the specific cause) rather than leaving
		// the operator with nothing to act on.
		message = "Something unexpected went wrong and we couldn't complete this request. Try again in a moment; if it keeps happening, check the logs for the specific error."
	}
	return appendFailureRecommendation(message, input.Summary)
}

// providerUnavailabilityReasonCodes are fallback reason codes (from
// classifyInferenceError) that mean a capable model provider was temporarily
// unreachable — distinct from a quality/contract-driven fallback. Authentication
// failures are excluded: those are a configuration problem with their own message,
// not a transient "try again" condition.
var providerUnavailabilityReasonCodes = map[string]struct{}{
	"provider_unreachable":       {},
	"provider_credit_exhausted":  {},
	"provider_circuit_open":      {},
	"provider_timeout":           {},
	"provider_selection_failure": {},
	"model_unavailable":          {},
}

// providerDegradationDuringTurn reports whether the turn fell back because a
// capable model provider was unreachable. When true, a terminal guard-exhaustion
// or empty-response failure is best explained as a temporary provider outage that
// forced a limited fallback — not as the model's own inability to answer.
// modelsIgnoredRequiredToolDuringTurn reports whether the turn fell back because a
// model accepted tool_choice=required but returned no tool calls (ignored it). The
// honest explanation is that no reachable model would perform the required tool
// action — not that the request was unanswerable.
// localSpeedRemedy states why the local model is slow and what to do about it, based
// on the backend that ACTUALLY served rather than an assumption (KOP-190 (#438)).
//
// Each branch must be true of the machine it is shown on. An empty backend means the
// bundled host never reported one, so we say nothing about hardware at all: an honest
// silence beats a confident guess, and a wrong hardware claim destroys trust in every
// other diagnosis the system offers.
func localSpeedRemedy(backend string) string {
	switch {
	case llm.ChatHostBackendIsGPUAccelerated(backend):
		// Already offloading. Do NOT advise enabling offload; the remaining lever is
		// model size.
		return "The bundled local model is already GPU-accelerated (" + backend +
			"), so this is the model's size rather than a setting you have left off; a smaller or faster local model, or a cloud route for heavy turns, lets turns like this finish."
	case backend == llm.ChatHostBackendCPU:
		return "The bundled local model is running on CPU here, so it can be slow; enabling GPU offload for the bundled model, or a faster or lighter local model, lets turns like this finish."
	default:
		return "A faster or lighter local model, or a cloud route for heavy turns, lets turns like this finish."
	}
}

func modelsIgnoredRequiredToolDuringTurn(events []turndiag.TurnDiagnosticEvent) bool {
	for _, ev := range events {
		if ev.Type != "fallback_triggered" {
			continue
		}
		if code, _ := ev.Details["reason_code"].(string); code == "model_ignored_required_tool_choice" {
			return true
		}
	}
	return false
}

func providerDegradationDuringTurn(events []turndiag.TurnDiagnosticEvent) bool {
	for _, ev := range events {
		if ev.Type != "fallback_triggered" {
			continue
		}
		code, _ := ev.Details["reason_code"].(string)
		if _, degraded := providerUnavailabilityReasonCodes[code]; degraded {
			return true
		}
	}
	return false
}

// timeoutOnlyDegradation reports whether the turn's provider degradation was due
// PURELY to inference timeouts (the model took too long), with no network /
// credit / unreachable / circuit reason present. On a local-first box this is a
// slow local model exceeding its deadline — a deterministic speed limit, not the
// "providers unreachable (network or credit limits)" the generic message claims,
// and not necessarily temporary. Answer-fidelity: name the real, durable cause.
func timeoutOnlyDegradation(events []turndiag.TurnDiagnosticEvent) bool {
	sawTimeout := false
	for _, ev := range events {
		if ev.Type != "fallback_triggered" {
			continue
		}
		switch code, _ := ev.Details["reason_code"].(string); code {
		case "provider_timeout":
			sawTimeout = true
		case "provider_unreachable", "provider_credit_exhausted",
			"provider_authentication_failure", "provider_circuit_open",
			"provider_selection_failure", "model_unavailable":
			// A non-timeout degradation is present — defer to the generic message.
			return false
		}
	}
	return sawTimeout
}

// breakerOpenBlockedTurnProvider returns the provider whose OPEN circuit breaker
// blocked this turn's only route — a provider_circuit_open skip with no model
// attempt actually running (InferenceAttempts == 0). It returns "" when at least
// one model ran (the failure is then not a pure breaker block) or when no
// circuit-open skip was recorded. This lets the presenter name the stuck-breaker
// outage distinctly instead of the generic "providers unreachable" line, which
// misattributes a self-recovering local breaker to a network/credit outage.
func breakerOpenBlockedTurnProvider(summary *turndiag.TurnDiagnosticSummary, events []turndiag.TurnDiagnosticEvent) string {
	if summary != nil && summary.InferenceAttempts > 0 {
		return ""
	}
	for _, ev := range events {
		if ev.Type != "fallback_triggered" {
			continue
		}
		if code, _ := ev.Details["reason_code"].(string); code != "provider_circuit_open" {
			continue
		}
		if p, _ := ev.Details["provider"].(string); strings.TrimSpace(p) != "" {
			return p
		}
	}
	return ""
}

// attemptCount returns how many model attempts this turn made, for honest
// "after N attempts" framing. It prefers total inference attempts, falling
// back to the guard retry count (+1 for the initial attempt).
func attemptCount(summary *turndiag.TurnDiagnosticSummary) int {
	if summary == nil {
		return 0
	}
	n := summary.InferenceAttempts
	if c := summary.GuardRetryCount + 1; c > n {
		n = c
	}
	return n
}

// framedAttempt builds a plain-language, platform-voice ("we") failure line.
// It prefixes the honest attempt count only when the turn actually retried
// (>= 2 attempts). rest continues the sentence after "we " — e.g.
// "couldn't get an answer we were confident enough to send.".
func framedAttempt(summary *turndiag.TurnDiagnosticSummary, rest string) string {
	if n := attemptCount(summary); n >= 2 {
		return fmt.Sprintf("After %d attempts, we %s", n, rest)
	}
	return "We " + rest
}

func voiceDisabledMessage(err *voice.Error) string {
	if err == nil || err.Err == nil {
		return "Voice is turned off. Enable it in Roboticus settings or config before sending audio."
	}
	lower := strings.ToLower(err.Err.Error())
	switch {
	case strings.Contains(lower, "input"):
		return "Voice input is turned off. Enable voice input in Roboticus settings or config before sending audio."
	case strings.Contains(lower, "output"):
		return "Voice output is turned off. Enable voice output in Roboticus settings or config before requesting audio responses."
	default:
		return "Voice is turned off. Enable it in Roboticus settings or config before using audio."
	}
}

// turnElapsedSuffix renders " (the turn ran ~Ns)" from the recorded turn duration so a
// timeout message can state concretely how long the model worked before the limit, or
// "" when the duration is unknown.
func turnElapsedSuffix(summary *turndiag.TurnDiagnosticSummary) string {
	if summary == nil || summary.TotalMs <= 0 {
		return ""
	}
	return fmt.Sprintf(" (the turn ran ~%ds)", summary.TotalMs/1000)
}

func appendFailureRecommendation(message string, summary *turndiag.TurnDiagnosticSummary) string {
	rec := sanitizedFailureRecommendation(summary)
	if rec == "" {
		return message
	}
	return strings.TrimSpace(message) + " Suggested next step: " + rec
}

func sanitizedFailureRecommendation(summary *turndiag.TurnDiagnosticSummary) string {
	if summary == nil || strings.TrimSpace(summary.RecommendationsJSON) == "" {
		return ""
	}
	var recs []turndiag.TurnRecommendation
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

func sanitizedFailureNarrative(summary *turndiag.TurnDiagnosticSummary) string {
	if summary == nil {
		return ""
	}
	narrative := strings.TrimSpace(summary.UserNarrative)
	if narrative == "" || turndiag.NeedsDerivedNarrative(narrative) {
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
