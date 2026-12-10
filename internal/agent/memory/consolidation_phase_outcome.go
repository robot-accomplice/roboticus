package memory

import (
	"context"
	"sync"
)

// WHY. A curation run recorded only how many rows each step changed. On a live instance
// (2026-12-05 to 2026-12-09) 79 of 94 runs promoted nothing, and the record could not say whether
// a step had no input, found input it could not use, or skipped input on purpose. Each step now
// records its input and, when it changes nothing, why. consolidation_log.phases_json keeps it,
// so the dreaming plan can track curation over time (docs/design/dreaming-plan.md, phase 0).

// PhaseOutcome is one curation step of one run.
type PhaseOutcome struct {
	Name    string `json:"name"`
	Input   int    `json:"input"` // rows the step considered; -1 when the step does not report it
	Changed int    `json:"changed"`
	Reason  string `json:"reason,omitempty"` // why the step changed nothing, when it says
}

type phaseNotesKey struct{}

// phaseNotes collects what steps report about their input during one run.
type phaseNotes struct {
	mu    sync.Mutex
	notes map[string]PhaseOutcome
}

func withPhaseNotes(ctx context.Context) (context.Context, *phaseNotes) {
	n := &phaseNotes{notes: map[string]PhaseOutcome{}}
	return context.WithValue(ctx, phaseNotesKey{}, n), n
}

// notePhase records a step's input, and the reason it changes nothing when it changes nothing.
// A step that runs outside a curation run (a test, a repair command) records nothing.
func notePhase(ctx context.Context, name string, input int, reason string) {
	n, _ := ctx.Value(phaseNotesKey{}).(*phaseNotes)
	if n == nil {
		return
	}
	n.mu.Lock()
	n.notes[name] = PhaseOutcome{Name: name, Input: input, Reason: reason}
	n.mu.Unlock()
}

// outcome merges what the step reported with what it changed.
func (n *phaseNotes) outcome(name string, changed int) PhaseOutcome {
	n.mu.Lock()
	o, ok := n.notes[name]
	n.mu.Unlock()
	if !ok {
		o = PhaseOutcome{Name: name, Input: -1}
	}
	o.Changed = changed
	if changed > 0 {
		o.Reason = ""
	}
	return o
}

// Names of the steps that report their input. The other steps are named where Run calls them.
const (
	phaseEpisodicPromotionName   = "episodic_promotion"
	phaseEpisodeDistillationName = "episode_distillation"
)
