package listen

import (
	"context"
	"math"
	"strings"

	"roboticus/internal/core"
)

// TurnEndDecision reports whether an utterance appears semantically complete.
type TurnEndDecision struct {
	Complete bool
	Reason   string
}

// TurnEndEvaluator judges whether a partial transcript represents a finished turn
// or a mid-thought pause. Implementations may be lexical/heuristic or backed by
// a local Smart Turn ONNX/HTTP classifier.
type TurnEndEvaluator interface {
	EvaluateTurnEnd(ctx context.Context, transcript string) TurnEndDecision
}

// HeuristicTurnEndEvaluator is a zero-dependency default evaluator that detects
// trailing conjunctions, prepositions, fillers, and open punctuation so the VAD
// extends its hangover instead of cutting off the speaker mid-clause.
type HeuristicTurnEndEvaluator struct{}

var incompleteTrailingTokens = map[string]bool{
	"and": true, "but": true, "or": true, "so": true, "because": true,
	"that": true, "which": true, "who": true, "if": true, "when": true,
	"while": true, "although": true, "though": true, "unless": true,
	"about": true, "with": true, "for": true, "from": true, "into": true,
	"to": true, "of": true, "in": true, "on": true, "at": true,
	"uh": true, "um": true, "er": true, "like": true, "well": true,
}

func (HeuristicTurnEndEvaluator) EvaluateTurnEnd(_ context.Context, transcript string) TurnEndDecision {
	trimmed := strings.TrimSpace(transcript)
	if trimmed == "" {
		return TurnEndDecision{Complete: false, Reason: "empty"}
	}
	last := trimmed[len(trimmed)-1]
	switch last {
	case '.', '!', '?':
		return TurnEndDecision{Complete: true, Reason: "terminal_punctuation"}
	case ',', ':', ';', '-':
		return TurnEndDecision{Complete: false, Reason: "open_punctuation"}
	}
	fields := strings.Fields(trimmed)
	if len(fields) == 0 {
		return TurnEndDecision{Complete: false, Reason: "empty"}
	}
	tail := strings.ToLower(strings.Trim(fields[len(fields)-1], `"'()[]`))
	if incompleteTrailingTokens[tail] {
		return TurnEndDecision{Complete: false, Reason: "trailing_continuation_word"}
	}
	return TurnEndDecision{Complete: true, Reason: "complete_clause"}
}

// EffectiveHangoverFrames returns the silence-frame threshold for the current
// utterance: when AdaptiveTurnEnd is enabled and the partial utterance is still
// mid-clause (incomplete == true), hangover scales by MidClauseHangoverMultiplier.
func (cfg VADConfig) EffectiveHangoverFrames(incomplete bool) int {
	base := cfg.HangoverFrames
	if !cfg.AdaptiveTurnEnd || !incomplete || base <= 0 {
		return base
	}
	mult := cfg.MidClauseHangoverMultiplier
	if mult <= 1.0 {
		mult = core.DefaultListenMidClauseHangoverMultiplier
	}
	return int(math.Ceil(float64(base) * mult))
}
