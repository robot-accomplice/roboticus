package pipeline

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/pipeline/turndiag"
	"roboticus/internal/voice"
)

func TestUserVisibleFailureMessage_GuardExhaustedIsPlainAndSanitized(t *testing.T) {
	err := core.WrapError(
		core.ErrLLM,
		"inference failed",
		fmt.Errorf("%w: after bounded retries, last reason: scheduler inventory follow-up introduced identifiers not present in observed prior inventory", core.ErrGuardExhausted),
	)

	msg := UserVisibleFailureMessage(err)
	if !strings.Contains(msg, "couldn't get an answer we were confident") {
		t.Fatalf("message = %q, want plain platform-voice guard explanation", msg)
	}
	for _, leaked := range []string{
		"guard retries exhausted",
		"scheduler inventory follow-up",
		"bounded retries",
	} {
		if strings.Contains(msg, leaked) {
			t.Fatalf("message leaked raw guard detail %q: %q", leaked, msg)
		}
	}
}

// A transient SQLite write-lock (SQLITE_BUSY, e.g. a maintenance hygiene run
// holding the single WAL writer) is infrastructure contention, not a failure of
// the request. The generic default message reads as "your request failed" and
// hides the real, transient cause (Rule 13/17). It must be classified honestly
// and invite a resend, without leaking raw driver detail.
func TestUserVisibleFailureMessage_DatabaseBusyIsHonestTransient(t *testing.T) {
	err := core.WrapError(core.ErrLLM, "inference failed",
		errors.New("database is locked (5) (SQLITE_BUSY)"))

	msg := UserVisibleFailureMessage(err)
	if !strings.Contains(strings.ToLower(msg), "busy") {
		t.Fatalf("message = %q, want honest transient-busy explanation", msg)
	}
	if strings.Contains(msg, "Something unexpected went wrong and we couldn't complete this request.") {
		t.Fatalf("transient database-busy was masked as a generic request failure: %q", msg)
	}
	for _, leaked := range []string{"SQLITE_BUSY", "database is locked"} {
		if strings.Contains(msg, leaked) {
			t.Fatalf("message leaked raw driver detail %q: %q", leaked, msg)
		}
	}
}

// The generic ErrLLM catch-all (an unclassified model-layer error, reached after the
// routing/fallback + retry machinery already failed) must NOT be a content-free,
// model-blaming dead-end. The scrapped "unable to get a meaningful response" giveup
// violated the presenter's bar: honest our-side attribution + a concrete next step,
// never a giveup. WHY this matters: a dead-end giveup reads as the model judging the
// request unanswerable and leaves the operator with nothing to do.
func TestUserVisibleFailureMessage_GenericLLMErrorIsHonestNotADeadEnd(t *testing.T) {
	msg := UserVisibleFailureMessage(core.WrapError(core.ErrLLM, "thinking failed", errors.New("unexpected decode glitch")))
	if strings.Contains(strings.ToLower(msg), "meaningful response") {
		t.Fatalf("the scrapped canned giveup resurfaced: %q", msg)
	}
	if !strings.Contains(strings.ToLower(msg), "on our side") {
		t.Fatalf("message must attribute the failure to our side, not the request: %q", msg)
	}
	if !strings.Contains(strings.ToLower(msg), "send it again") {
		t.Fatalf("message must offer a concrete next step, not give up: %q", msg)
	}
}

func TestUserVisibleFailureMessage_GuardExhaustedFramesAttemptCount(t *testing.T) {
	termErr := NewTerminalFailure(
		core.WrapError(core.ErrLLM, "inference failed",
			fmt.Errorf("%w: after bounded retries", core.ErrGuardExhausted)),
		turndiag.TurnDiagnosticSummary{InferenceAttempts: 3},
		nil,
	)
	msg := UserVisibleFailureMessage(termErr)
	if !strings.Contains(msg, "After 3 attempts, we couldn't get an answer") {
		t.Fatalf("message = %q, want honest attempt count framing", msg)
	}
}

func TestUserVisibleFailureMessage_ProviderDegradationFailsLoudWithCause(t *testing.T) {
	// Capable providers were unreachable (deepseek network error, moonshot credit),
	// inference fell to a limited model, and guards exhausted. The message must name
	// the real cause (a temporary provider outage), not read as the model's own
	// inability or deliver a weak fallback's fabrication.
	events := []turndiag.TurnDiagnosticEvent{
		{Type: "fallback_triggered", Details: map[string]any{"reason_code": "provider_unreachable"}},
		{Type: "fallback_triggered", Details: map[string]any{"reason_code": "provider_credit_exhausted"}},
	}
	termErr := NewTerminalFailure(
		fmt.Errorf("%w: after bounded retries", core.ErrGuardExhausted),
		turndiag.TurnDiagnosticSummary{InferenceAttempts: 4},
		events,
	)
	msg := UserVisibleFailureMessage(termErr)
	if !strings.Contains(msg, "providers were unreachable") {
		t.Fatalf("message = %q, want honest provider-degradation cause", msg)
	}
	for _, leaked := range []string{"provider_unreachable", "provider_credit_exhausted", "fallback_triggered"} {
		if strings.Contains(msg, leaked) {
			t.Fatalf("message leaked raw diagnostic %q: %q", leaked, msg)
		}
	}
}

func TestUserVisibleFailureMessage_ModelsIgnoredRequiredToolFailsLoud(t *testing.T) {
	// The turn needed a tool action but the only reachable model accepted
	// tool_choice=required and returned no tool call (ignored it). The message must
	// say that honestly, not narrate/fabricate or read as a generic give-up.
	events := []turndiag.TurnDiagnosticEvent{
		{Type: "fallback_triggered", Details: map[string]any{"reason_code": "model_ignored_required_tool_choice"}},
	}
	termErr := NewTerminalFailure(
		fmt.Errorf("%w: after bounded retries", core.ErrGuardExhausted),
		turndiag.TurnDiagnosticSummary{InferenceAttempts: 3},
		events,
	)
	msg := UserVisibleFailureMessage(termErr)
	if !strings.Contains(msg, "needs a tool action") || !strings.Contains(msg, "without calling a tool") {
		t.Fatalf("message = %q, want honest ignore-required-tool cause", msg)
	}
	// Fix 4 (loyd, 2026-11-18): the host had one model. The message must not
	// claim that another model exists or is unavailable.
	for _, claim := range []string{"usual", "unavailable", "only model", "other model"} {
		if strings.Contains(strings.ToLower(msg), claim) {
			t.Fatalf("message makes an other-model claim (%q): %q", claim, msg)
		}
	}
}

func TestUserVisibleFailureMessage_GuardExhaustedWithoutDegradationStaysGeneric(t *testing.T) {
	// A non-provider (quality/contract) fallback must NOT be attributed to an outage.
	events := []turndiag.TurnDiagnosticEvent{
		{Type: "fallback_triggered", Details: map[string]any{"reason_code": "invalid_request"}},
	}
	termErr := NewTerminalFailure(
		fmt.Errorf("%w: after bounded retries", core.ErrGuardExhausted),
		turndiag.TurnDiagnosticSummary{InferenceAttempts: 2},
		events,
	)
	msg := UserVisibleFailureMessage(termErr)
	if strings.Contains(msg, "providers were unreachable") {
		t.Fatalf("non-degradation exhaustion must not claim a provider outage: %q", msg)
	}
	if !strings.Contains(msg, "couldn't get an answer") {
		t.Fatalf("want generic guard-exhaustion framing, got %q", msg)
	}
}

func TestUserVisibleFailureMessage_ToolCallHistoryIsPlainAndSanitized(t *testing.T) {
	err := core.WrapError(
		core.ErrLLM,
		"all providers failed",
		fmt.Errorf(`provider moonshot returned 400: {"error":{"message":"Invalid request: an assistant message with 'tool_calls' must be followed by tool messages responding to each 'tool_call_id'. The following tool_call_ids did not have response messages: glob_files:2"}}`),
	)

	msg := UserVisibleFailureMessage(err)
	if !strings.Contains(msg, "coordinating a tool") {
		t.Fatalf("message = %q, want plain tool-handoff explanation", msg)
	}
	for _, leaked := range []string{
		"glob_files:2",
		"tool_call_id",
		"provider moonshot",
		"Invalid request",
	} {
		if strings.Contains(msg, leaked) {
			t.Fatalf("message leaked raw provider detail %q: %q", leaked, msg)
		}
	}
}

func TestUserVisibleFailureMessage_VoiceDisabledIsActionable(t *testing.T) {
	msg := UserVisibleFailureMessage(&voice.Error{
		Class: voice.FailureDisabled,
		Err:   fmt.Errorf("voice input is disabled"),
	})
	if !strings.Contains(msg, "Voice input is turned off") {
		t.Fatalf("message = %q, want voice input disabled explanation", msg)
	}
	if !strings.Contains(msg, "Enable voice input") {
		t.Fatalf("message = %q, want operator action", msg)
	}
}

func TestPresentUserVisibleFailure_UsesSafeDiagnosticNarrative(t *testing.T) {
	recs, err := json.Marshal([]turndiag.TurnRecommendation{{
		Kind:            "provider_recovery",
		ReasonCode:      "rate_limited",
		Confidence:      0.91,
		UserExplanation: "Wait a moment and retry, or choose another configured model.",
	}})
	if err != nil {
		t.Fatal(err)
	}
	termErr := NewTerminalFailure(
		core.WrapError(core.ErrLLM, "inference failed", core.NewError(core.ErrRateLimited, "provider retry window")),
		turndiag.TurnDiagnosticSummary{
			Status:              "degraded",
			UserNarrative:       "The model route timed out while trying to complete the request, so the turn stopped before producing a verified answer.",
			RecommendationsJSON: string(recs),
		},
		[]turndiag.TurnDiagnosticEvent{{
			Type:        "turn_failed",
			Status:      "error",
			UserSummary: "The system could not complete this turn cleanly.",
		}},
	)

	msg := UserVisibleFailureMessage(termErr)
	if !strings.Contains(msg, "model route timed out") {
		t.Fatalf("message = %q, want diagnostic narrative", msg)
	}
	if !strings.Contains(msg, "Suggested next step: Wait a moment and retry") {
		t.Fatalf("message = %q, want structured recommendation", msg)
	}
	if !errors.Is(termErr, core.ErrLLM) || !errors.Is(termErr, core.ErrRateLimited) {
		t.Fatalf("terminal failure did not preserve wrapped error categories: %v", termErr)
	}
}

func TestPresentUserVisibleFailure_AppendsSafeRecommendationToFallback(t *testing.T) {
	recs, err := json.Marshal([]turndiag.TurnRecommendation{{
		Kind:            "permission_recovery",
		ReasonCode:      "access_denied",
		Confidence:      0.88,
		UserExplanation: "Grant the integration permission, then retry the request.",
	}})
	if err != nil {
		t.Fatal(err)
	}
	termErr := NewTerminalFailure(
		core.WrapError(core.ErrLLM, "all providers failed", core.NewError(core.ErrUnauthorized, "bad key")),
		turndiag.TurnDiagnosticSummary{RecommendationsJSON: string(recs)},
		nil,
	)

	msg := UserVisibleFailureMessage(termErr)
	if !strings.Contains(msg, "rejected our access") {
		t.Fatalf("message = %q, want platform-voice access fallback", msg)
	}
	if !strings.Contains(msg, "Suggested next step: Grant the integration permission") {
		t.Fatalf("message = %q, want recommendation from diagnostics", msg)
	}
}

func TestPresentUserVisibleFailure_RejectsUnsafeDiagnosticNarrative(t *testing.T) {
	recs, err := json.Marshal([]turndiag.TurnRecommendation{{
		Kind:            "unsafe_recovery",
		ReasonCode:      "raw_provider_error",
		Confidence:      0.7,
		UserExplanation: `provider returned {"error":{"message":"tool_call_id glob_files:2 missing"}}`,
	}})
	if err != nil {
		t.Fatal(err)
	}
	termErr := NewTerminalFailure(
		core.WrapError(core.ErrLLM, "inference failed", core.NewError(core.ErrRateLimited, "provider retry window")),
		turndiag.TurnDiagnosticSummary{
			Status:              "degraded",
			UserNarrative:       `provider moonshot returned {"error":{"message":"tool_call_id glob_files:2 missing"}}`,
			RecommendationsJSON: string(recs),
		},
		nil,
	)

	msg := UserVisibleFailureMessage(termErr)
	if !strings.Contains(msg, "temporarily limiting our requests") {
		t.Fatalf("message = %q, want fallback classification", msg)
	}
	for _, leaked := range []string{"moonshot", "tool_call_id", "glob_files:2"} {
		if strings.Contains(msg, leaked) {
			t.Fatalf("message leaked unsafe diagnostic narrative %q: %q", leaked, msg)
		}
	}
}

func TestUserVisibleFailureMessage_NoModelConfiguredIncludesRecoveryPath(t *testing.T) {
	err := core.WrapError(
		core.ErrLLM,
		"inference failed",
		core.NewError(core.ErrLLM, "no providers available"),
	)

	msg := UserVisibleFailureMessage(err)
	for _, want := range []string{
		"don't have a usable model configured",
		"Roboticus Settings",
		"`roboticus config set models.primary <provider/model>`",
	} {
		if !strings.Contains(msg, want) {
			t.Fatalf("message = %q, want %q", msg, want)
		}
	}
}

func TestUserVisibleFailureMessage_ExternalDependencyCategories(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{
			name: "credit",
			err:  core.WrapError(core.ErrLLM, "all providers failed", core.NewError(core.ErrCreditExhausted, "insufficient credits")),
			want: "out of credits",
		},
		{
			name: "rate_limit",
			err:  core.WrapError(core.ErrLLM, "all providers failed", core.NewError(core.ErrRateLimited, "too many requests")),
			want: "temporarily limiting our requests",
		},
		{
			name: "auth",
			err:  core.WrapError(core.ErrLLM, "all providers failed", core.NewError(core.ErrUnauthorized, "bad key")),
			want: "rejected our access",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msg := UserVisibleFailureMessage(tt.err)
			if !strings.Contains(msg, tt.want) {
				t.Fatalf("message = %q, want %q", msg, tt.want)
			}
		})
	}
}

func TestUserVisibleFailureMessage_ContextCapacityIsAttributed(t *testing.T) {
	// Intent: when a request fails because it exceeded the model's context
	// window, the user-facing message must attribute the cause to its source
	// (context capacity) instead of a generic "something went wrong". We have
	// the intelligence (the provider rejected it for context length), so we say
	// so — and we must rank this above the generic ErrLLM case it is wrapped in.
	err := core.WrapError(core.ErrLLM, "all providers failed",
		core.NewError(core.ErrContextCapacity, "provider deepseek returned 400: context length exceeded"))
	msg := UserVisibleFailureMessage(err)
	if !strings.Contains(strings.ToLower(msg), "context") {
		t.Fatalf("message must attribute the context-capacity cause, got %q", msg)
	}
	if strings.Contains(msg, "Something went wrong") || strings.Contains(msg, "meaningful response from the model") {
		t.Fatalf("message must not fall back to a generic failure, got %q", msg)
	}
}

func TestUserVisibleFailureMessage_UnsupportedImageRouteIsActionable(t *testing.T) {
	err := core.WrapError(
		core.ErrLLM,
		"all providers failed",
		core.NewError(core.ErrLLM, "provider deepseek does not support image content for model deepseek-v4-flash"),
	)

	msg := UserVisibleFailureMessage(err)
	for _, want := range []string{
		"can't read images",
		"vision-capable model",
		"image preprocessing",
	} {
		if !strings.Contains(msg, want) {
			t.Fatalf("message = %q, want %q", msg, want)
		}
	}
	for _, leaked := range []string{"provider deepseek", "deepseek-v4-flash"} {
		if strings.Contains(msg, leaked) {
			t.Fatalf("message leaked route detail %q: %q", leaked, msg)
		}
	}
}

// Framework fallbacks speak as the platform ("we"), never in the agent
// persona's first-person singular ("I"/"my"/"me"). See rule
// no-canned-first-person-fallbacks.
func TestUserVisibleFailureMessage_FallbacksUsePlatformVoiceNotAgentVoice(t *testing.T) {
	errs := []error{
		core.WrapError(core.ErrLLM, "inference failed", fmt.Errorf("%w: after bounded retries", core.ErrGuardExhausted)),
		core.WrapError(core.ErrLLM, "all providers failed", core.NewError(core.ErrCreditExhausted, "insufficient credits")),
		core.WrapError(core.ErrLLM, "all providers failed", core.NewError(core.ErrRateLimited, "too many requests")),
		core.WrapError(core.ErrLLM, "all providers failed", core.NewError(core.ErrUnauthorized, "bad key")),
		core.WrapError(core.ErrLLM, "all providers failed", fmt.Errorf("assistant message with tool_calls missing tool_call_id")),
		core.WrapError(core.ErrLLM, "all providers failed", fmt.Errorf("empty response")),
		core.NewError(core.ErrLLM, "generic provider failure"),
		fmt.Errorf("plain runtime stop"),
	}

	agentSingular := map[string]bool{
		"i": true, "i'm": true, "i've": true, "i'll": true,
		"my": true, "me": true, "myself": true, "mine": true,
	}
	for _, err := range errs {
		msg := UserVisibleFailureMessage(err)
		for _, w := range strings.Fields(strings.ToLower(msg)) {
			token := strings.Trim(w, ".,!?;:\"'`()")
			if agentSingular[token] {
				t.Fatalf("framework fallback used agent first-person-singular %q: %q", token, msg)
			}
		}
	}
}
