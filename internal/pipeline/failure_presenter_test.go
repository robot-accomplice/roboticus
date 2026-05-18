package pipeline

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/voice"
)

func TestUserVisibleFailureMessage_GuardExhaustedIsPlainAndSanitized(t *testing.T) {
	err := core.WrapError(
		core.ErrLLM,
		"inference failed",
		fmt.Errorf("%w: after bounded retries, last reason: scheduler inventory follow-up introduced identifiers not present in observed prior inventory", core.ErrGuardExhausted),
	)

	msg := UserVisibleFailureMessage(err)
	if !strings.HasPrefix(msg, "Error:") || !strings.Contains(msg, "could not be verified safely") {
		t.Fatalf("message = %q, want framework fallback guard explanation", msg)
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

func TestUserVisibleFailureMessage_ToolCallHistoryIsPlainAndSanitized(t *testing.T) {
	err := core.WrapError(
		core.ErrLLM,
		"all providers failed",
		fmt.Errorf(`provider moonshot returned 400: {"error":{"message":"Invalid request: an assistant message with 'tool_calls' must be followed by tool messages responding to each 'tool_call_id'. The following tool_call_ids did not have response messages: glob_files:2"}}`),
	)

	msg := UserVisibleFailureMessage(err)
	if !strings.HasPrefix(msg, "Error:") || !strings.Contains(msg, "internal tool handoff failed") {
		t.Fatalf("message = %q, want framework fallback tool handoff explanation", msg)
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
	if !strings.Contains(msg, "voice input is disabled") {
		t.Fatalf("message = %q, want voice input disabled explanation", msg)
	}
	if !strings.Contains(msg, "Enable voice input") {
		t.Fatalf("message = %q, want operator action", msg)
	}
	if strings.Contains(msg, "turn could not be completed") {
		t.Fatalf("message = %q, should not use generic fallback", msg)
	}
}

func TestPresentUserVisibleFailure_UsesSafeDiagnosticNarrative(t *testing.T) {
	recs, err := json.Marshal([]TurnRecommendation{{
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
		TurnDiagnosticSummary{
			Status:              "degraded",
			UserNarrative:       "The model route timed out while trying to complete the request, so the turn stopped before producing a verified answer.",
			RecommendationsJSON: string(recs),
		},
		[]TurnDiagnosticEvent{{
			Type:        "turn_failed",
			Status:      "error",
			UserSummary: "The system could not complete this turn cleanly.",
		}},
	)

	msg := UserVisibleFailureMessage(termErr)
	if !strings.Contains(msg, "model route timed out") {
		t.Fatalf("message = %q, want diagnostic narrative", msg)
	}
	if !strings.Contains(msg, "Nothing further was completed.") {
		t.Fatalf("message = %q, want explicit completion boundary", msg)
	}
	if !strings.Contains(msg, "Suggested next step: Wait a moment and retry") {
		t.Fatalf("message = %q, want structured recommendation", msg)
	}
	if !errors.Is(termErr, core.ErrLLM) || !errors.Is(termErr, core.ErrRateLimited) {
		t.Fatalf("terminal failure did not preserve wrapped error categories: %v", termErr)
	}
}

func TestPresentUserVisibleFailure_AppendsSafeRecommendationToFallback(t *testing.T) {
	recs, err := json.Marshal([]TurnRecommendation{{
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
		TurnDiagnosticSummary{RecommendationsJSON: string(recs)},
		nil,
	)

	msg := UserVisibleFailureMessage(termErr)
	if !strings.HasPrefix(msg, "Error:") {
		t.Fatalf("message = %q, want framework fallback prefix", msg)
	}
	if !strings.Contains(msg, "Suggested next step: Grant the integration permission") {
		t.Fatalf("message = %q, want recommendation from diagnostics", msg)
	}
}

func TestPresentUserVisibleFailure_RejectsUnsafeDiagnosticNarrative(t *testing.T) {
	recs, err := json.Marshal([]TurnRecommendation{{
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
		TurnDiagnosticSummary{
			Status:              "degraded",
			UserNarrative:       `provider moonshot returned {"error":{"message":"tool_call_id glob_files:2 missing"}}`,
			RecommendationsJSON: string(recs),
		},
		nil,
	)

	msg := UserVisibleFailureMessage(termErr)
	if !strings.Contains(msg, "temporarily limiting requests") {
		t.Fatalf("message = %q, want fallback classification", msg)
	}
	if !strings.HasPrefix(msg, "Error:") {
		t.Fatalf("message = %q, want framework-originated fallback", msg)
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
	if !strings.HasPrefix(msg, "Error:") {
		t.Fatalf("message = %q, want framework-originated fallback", msg)
	}
	for _, want := range []string{
		"no usable model is configured",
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
			want: "temporarily limiting requests",
		},
		{
			name: "auth",
			err:  core.WrapError(core.ErrLLM, "all providers failed", core.NewError(core.ErrUnauthorized, "bad key")),
			want: "rejected access",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msg := UserVisibleFailureMessage(tt.err)
			if !strings.Contains(msg, tt.want) {
				t.Fatalf("message = %q, want %q", msg, tt.want)
			}
			if !strings.HasPrefix(msg, "Error:") {
				t.Fatalf("message = %q, want framework-originated fallback", msg)
			}
		})
	}
}

func TestUserVisibleFailureMessage_UnsupportedImageRouteIsActionable(t *testing.T) {
	err := core.WrapError(
		core.ErrLLM,
		"all providers failed",
		core.NewError(core.ErrLLM, "provider deepseek does not support image content for model deepseek-v4-flash"),
	)

	msg := UserVisibleFailureMessage(err)
	if !strings.HasPrefix(msg, "Error:") {
		t.Fatalf("message = %q, want framework-originated fallback", msg)
	}
	for _, want := range []string{
		"selected model route does not support image input",
		"vision-capable model route",
		"centralized vision preprocessing",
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

func TestUserVisibleFailureMessage_CannedFallbacksNeverUseFirstPerson(t *testing.T) {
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

	for _, err := range errs {
		msg := UserVisibleFailureMessage(err)
		if !strings.HasPrefix(msg, "Error:") {
			t.Fatalf("message = %q, want framework-originated Error prefix", msg)
		}
		for _, forbidden := range []string{"I ", "I'm", "I've", "my ", "me ", "we ", "our "} {
			if strings.Contains(strings.ToLower(msg), strings.ToLower(forbidden)) {
				t.Fatalf("message used first-person fallback %q: %q", forbidden, msg)
			}
		}
	}
}
