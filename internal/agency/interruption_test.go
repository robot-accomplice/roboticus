package agency

import (
	"strings"
	"testing"

	"roboticus/internal/core"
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

	// Arrival at desk with known user awake + voice enabled routes high-value brief to spoken cue.
	arrival := ScoreInterruption(0.85, 0.80, InterruptionContext{
		OperatorAtDesk:  true,
		KnownUserNearby: true,
		UserAwake:       true,
		JustArrived:     true,
		VoiceEnabled:    true,
	}, th)
	if arrival.Channel != ChannelVoice {
		t.Fatalf("expected voice cue on presence arrival of awake known user, got %+v", arrival)
	}

	// Known user nearby & actively awake even during wall-clock quiet hours can still get voice cue.
	lateAwake := ScoreInterruption(0.85, 0.80, InterruptionContext{
		KnownUserNearby: true,
		UserAwake:       true,
		JustArrived:     true,
		InQuietHours:    true,
		VoiceEnabled:    true,
	}, th)
	if lateAwake.Channel != ChannelVoice {
		t.Fatalf("expected voice cue when known user is proven nearby and awake, got %+v", lateAwake)
	}

	// Known user nearby but NOT awake (idle/asleep) during quiet hours must be suppressed.
	quietAsleep := ScoreInterruption(0.85, 0.80, InterruptionContext{
		KnownUserNearby: true,
		UserAwake:       false,
		InQuietHours:    true,
		VoiceEnabled:    true,
	}, th)
	if quietAsleep.Channel != ChannelSuppress {
		t.Fatalf("expected quiet-hours suppression when user is not awake, got %+v", quietAsleep)
	}

	// Unknown user (KnownUserNearby=false, OperatorAtDesk=false) must NEVER trigger spoken voice.
	unknown := ScoreInterruption(0.95, 0.95, InterruptionContext{
		KnownUserNearby: false,
		UserAwake:       true,
		VoiceEnabled:    true,
	}, th)
	if unknown.Channel == ChannelVoice {
		t.Fatalf("unknown user must never trigger spoken voice outreach, got %+v", unknown)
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
