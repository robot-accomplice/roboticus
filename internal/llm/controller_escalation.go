package llm

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
)

const (
	shadowEscalationTimeout   = 3 * time.Second
	shadowEscalationMaxTokens = 48
)

type controllerCompleter interface {
	Complete(ctx context.Context, req *Request) (*Response, error)
}

// ShadowEscalationInput carries the turn context and the live deterministic
// router's escalation verdict so the auxiliary controller can be evaluated in
// shadow mode without affecting live routing (KOP-59).
type ShadowEscalationInput struct {
	TurnText              string
	PrimaryRoute          string
	DeterministicEscalate bool
	DeterministicReason   string
}

// ShadowEscalationOutcome records the shadow controller verdict alongside
// agreement with the live deterministic router.
type ShadowEscalationOutcome struct {
	ControllerEscalate bool
	Agreed             bool
	Reason             string
	LatencyMs          int64
	Err                error
}

// EvaluateShadowEscalation runs the auxiliary controller in shadow mode to
// decide whether a turn needs escalation to a heavier/cloud route, logs
// agreement/divergence against the deterministic decision, and never mutates
// live routing (KOP-59).
func EvaluateShadowEscalation(ctx context.Context, client controllerCompleter, model string, in ShadowEscalationInput) ShadowEscalationOutcome {
	if client == nil {
		return ShadowEscalationOutcome{Agreed: true, Reason: "no_controller_client"}
	}
	callCtx, cancel := context.WithTimeout(ctx, shadowEscalationTimeout)
	defer cancel()

	start := time.Now()
	resp, err := client.Complete(callCtx, &Request{
		Model:       strings.TrimSpace(model),
		NoReasoning: true,
		NoEscalate:  true,
		MaxTokens:   shadowEscalationMaxTokens,
		Messages: []Message{
			{
				Role:    "system",
				Content: `Decide if the user request requires escalating from a small local model to a larger/cloud model. Reply with JSON only: {"escalate": true|false, "reason": "short reason"}.`,
			},
			{
				Role:    "user",
				Content: strings.TrimSpace(in.TurnText),
			},
		},
	})
	elapsedMs := time.Since(start).Milliseconds()
	if err != nil {
		log.Debug().
			Err(err).
			Str("primary_route", in.PrimaryRoute).
			Int64("latency_ms", elapsedMs).
			Msg("controller_escalation_shadow: controller call failed")
		return ShadowEscalationOutcome{LatencyMs: elapsedMs, Err: err}
	}

	verdict, parseErr := parseShadowEscalationVerdict(resp.Content)
	if parseErr != nil {
		log.Debug().
			Err(parseErr).
			Str("primary_route", in.PrimaryRoute).
			Int64("latency_ms", elapsedMs).
			Msg("controller_escalation_shadow: unparseable controller verdict")
		return ShadowEscalationOutcome{LatencyMs: elapsedMs, Err: parseErr}
	}

	agreed := verdict.Escalate == in.DeterministicEscalate
	log.Info().
		Bool("agreed", agreed).
		Bool("deterministic_escalate", in.DeterministicEscalate).
		Bool("controller_escalate", verdict.Escalate).
		Str("deterministic_reason", in.DeterministicReason).
		Str("controller_reason", verdict.Reason).
		Str("primary_route", in.PrimaryRoute).
		Int64("latency_ms", elapsedMs).
		Msg("controller_escalation_shadow")

	return ShadowEscalationOutcome{
		ControllerEscalate: verdict.Escalate,
		Agreed:             agreed,
		Reason:             verdict.Reason,
		LatencyMs:          elapsedMs,
	}
}

type shadowEscalationPayload struct {
	Escalate bool   `json:"escalate"`
	Reason   string `json:"reason"`
}

func parseShadowEscalationVerdict(raw string) (shadowEscalationPayload, error) {
	trimmed := strings.TrimSpace(raw)
	if start := strings.IndexByte(trimmed, '{'); start >= 0 {
		if end := strings.LastIndexByte(trimmed, '}'); end > start {
			trimmed = trimmed[start : end+1]
		}
	}
	var out shadowEscalationPayload
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		return shadowEscalationPayload{}, err
	}
	return out, nil
}
