package agency

import (
	"fmt"
	"math"
	"strings"
)

const (
	ChannelVoice    = "voice"
	ChannelTelegram = "telegram"
	ChannelDigest   = "digest"
	ChannelSuppress = "suppress"

	defaultHighInterruptThreshold   = 0.45
	defaultMediumInterruptThreshold = 0.20

	costJustArrived = 0.15
	costNormalWork  = 0.45
	costBusyOrQuiet = 0.85
)

// InitiativeBrief is the decision-ready output produced by the read-only
// ActionClassPrepareBrief executor before interrupting the operator.
type InitiativeBrief struct {
	WhatChanged       string `json:"what_changed"`
	PreworkDone       string `json:"prework_done"`
	ProposedAction    string `json:"proposed_action"`
	WorthInterrupting bool   `json:"worth_interrupting"`
}

// FormatForOperator renders a concise, plain-English brief ready for approval.
func (b InitiativeBrief) FormatForOperator() string {
	var parts []string
	if s := strings.TrimSpace(b.WhatChanged); s != "" {
		parts = append(parts, s)
	}
	if s := strings.TrimSpace(b.PreworkDone); s != "" {
		parts = append(parts, s)
	}
	if s := strings.TrimSpace(b.ProposedAction); s != "" {
		parts = append(parts, fmt.Sprintf("Next step: %s", s))
	}
	return strings.Join(parts, "\n")
}

// InterruptionContext describes the operator's live attention state when an
// initiative brief is ready for delivery.
type InterruptionContext struct {
	OperatorAtDesk     bool
	KnownUserNearby    bool // true only when an enrolled known person was recently recognized
	UserAwake          bool // true only when live activity (HID idle / recent turn) confirms wakefulness
	JustArrived        bool
	InActiveTurn       bool
	InQuietHours       bool
	VoiceEnabled       bool
	FeedbackMultiplier float64 // <=0 defaults to 1.0; decays on dismissals, rises on acted
}

// InterruptionThresholds configures the net-score cutoffs for each delivery channel.
type InterruptionThresholds struct {
	High   float64
	Medium float64
}

// InterruptionScore is the auditable output of ScoreInterruption (recorded in
// agency_initiative_events for RCA).
type InterruptionScore struct {
	Value   float64 `json:"value"`
	Urgency float64 `json:"urgency"`
	Cost    float64 `json:"cost"`
	Net     float64 `json:"net"`
	Channel string  `json:"channel"`
	Reason  string  `json:"reason"`
}

// ScoreInterruption evaluates net = (effectiveValue * urgency) - cost and picks
// the least intrusive delivery channel justified by the score.
func ScoreInterruption(value, urgency float64, ctx InterruptionContext, th InterruptionThresholds) InterruptionScore {
	v := clamp01(value)
	u := clamp01(urgency)
	mult := ctx.FeedbackMultiplier
	if mult <= 0 {
		mult = 1.0
	}
	effectiveValue := clamp01(v * mult)

	high := th.High
	if high <= 0 {
		high = defaultHighInterruptThreshold
	}
	med := th.Medium
	if med <= 0 {
		med = defaultMediumInterruptThreshold
	}

	knownAwake := (ctx.KnownUserNearby || ctx.OperatorAtDesk) && ctx.UserAwake
	// Wall-clock quiet hours assume the operator is asleep; if we have live
	// evidence that a known user is physically nearby AND actively awake, do
	// not falsely treat them as asleep.
	effectiveQuiet := ctx.InQuietHours && !knownAwake

	cost := costNormalWork
	costReason := "normal_work"
	switch {
	case effectiveQuiet:
		cost = costBusyOrQuiet
		costReason = "quiet_hours"
	case ctx.InActiveTurn:
		cost = costBusyOrQuiet
		costReason = "active_turn"
	case ctx.JustArrived && knownAwake:
		cost = costJustArrived
		costReason = "presence_arrival"
	}

	net := math.Round((effectiveValue*u-cost)*1000) / 1000
	res := InterruptionScore{
		Value:   effectiveValue,
		Urgency: u,
		Cost:    cost,
		Net:     net,
	}

	switch {
	case net >= high && ctx.VoiceEnabled && knownAwake && !ctx.InActiveTurn:
		res.Channel = ChannelVoice
		res.Reason = "high_net_score_known_user_awake"
	case net >= med:
		res.Channel = ChannelTelegram
		res.Reason = "above_medium_threshold"
	case net > 0:
		res.Channel = ChannelDigest
		res.Reason = "positive_below_interrupt_threshold_" + costReason
	default:
		res.Channel = ChannelSuppress
		res.Reason = "cost_exceeds_value_" + costReason
	}
	return res
}

// AdjustFeedbackMultiplier updates a trigger category's relevance multiplier
// based on operator outcome ("acted", "dismissed", "ignored").
func AdjustFeedbackMultiplier(current float64, outcome string) float64 {
	if current <= 0 {
		current = 1.0
	}
	switch strings.ToLower(strings.TrimSpace(outcome)) {
	case "acted":
		return math.Min(1.5, math.Round((current*1.15)*100)/100)
	case "dismissed":
		return math.Max(0.25, math.Round((current*0.70)*100)/100)
	case "ignored":
		return math.Max(0.35, math.Round((current*0.85)*100)/100)
	default:
		return current
	}
}

func clamp01(x float64) float64 {
	if x < 0 {
		return 0
	}
	if x > 1 {
		return 1
	}
	return x
}
