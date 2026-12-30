package agency

import (
	"strings"
	"testing"

	"kopos/internal/core"
)

func TestPrepareBrief_IsReadOnlyAndHasExecutor(t *testing.T) {
	if !IsReadOnlyActionClass(ActionClassPrepareBrief) {
		t.Fatalf("prepare_brief must be read-only so pre-work cannot mutate external state")
	}
	if !HasExecutor(ActionClassPrepareBrief) {
		t.Fatalf("prepare_brief must have an executor so pre-work runs instead of degrading to propose_only")
	}
	cfg := core.AgencyConfig{
		Enabled:              true,
		AgencyLevel:          core.AgencyLevelConservative,
		AutonomyLevel:        core.AutonomyLevelAskForWrites,
		AllowedScopes:        []string{"tasks"},
		AllowedActionClasses: []string{"observe", "summarize", "diagnose"},
	}
	p := NewPolicy(cfg)
	dec := p.Classify(CandidateAction{
		ID:           "commitment-c1",
		Summary:      "Prepare brief for board meeting",
		Scope:        "tasks",
		ActionClass:  ActionClassPrepareBrief,
		Risk:         "low",
		EvidenceRefs: []string{"commitment:c1"},
	})
	if dec.Disposition != DispositionExecuteAllowed {
		t.Fatalf("expected prepare_brief to be execute_allowed under diagnose permission, got %s (%s)", dec.Disposition, dec.Reason)
	}
}

func TestScoreInterruption_PresenceArrivalVoiceVsQuietHoursAndFeedbackDecay(t *testing.T) {
	th := InterruptionThresholds{}

	// Arrival at desk with voice enabled routes high-value brief to spoken cue.
	arrival := ScoreInterruption(0.85, 0.80, InterruptionContext{
		OperatorAtDesk: true,
		JustArrived:    true,
		VoiceEnabled:   true,
	}, th)
	if arrival.Channel != ChannelVoice {
		t.Fatalf("expected voice cue on presence arrival, got %+v", arrival)
	}

	// Same routine item during quiet hours is suppressed rather than waking the user.
	quiet := ScoreInterruption(0.85, 0.80, InterruptionContext{
		OperatorAtDesk: true,
		InQuietHours:   true,
		VoiceEnabled:   true,
	}, th)
	if quiet.Channel != ChannelSuppress {
		t.Fatalf("expected quiet-hours suppression for routine item, got %+v", quiet)
	}

	// Repeated dismissals decay multiplier and demote a borderline alert out of Telegram.
	mult := AdjustFeedbackMultiplier(1.0, "dismissed")
	mult = AdjustFeedbackMultiplier(mult, "dismissed")
	demoted := ScoreInterruption(0.85, 0.80, InterruptionContext{
		OperatorAtDesk:     false,
		FeedbackMultiplier: mult,
	}, th)
	if demoted.Channel == ChannelTelegram || demoted.Channel == ChannelVoice {
		t.Fatalf("expected dismissed category to be demoted from active interruption, got %+v", demoted)
	}

	brief := InitiativeBrief{
		WhatChanged:    "Sarah replied on the Q1 contract.",
		PreworkDone:    "I compared her redline against our baseline.",
		ProposedAction: "Approve sending the 2-line confirmation?",
	}
	if got := brief.FormatForOperator(); !strings.Contains(got, "Next step: Approve") {
		t.Fatalf("unexpected formatted brief: %q", got)
	}
}
