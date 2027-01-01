package pipeline

import "roboticus/internal/pipeline/classify"

// SubgoalKind types a derived subgoal so executive-state population can treat it by kind. The untyped subgoal list was the root of the pronoun-scramble
// defect (foundation RCA CC-2): a conversational identity question captured as an executive-state
// "subgoal verified" entry scrambled the model's operator-vs-agent pronoun resolution. Kinds are
// decided by the embedding intent classifier — a semantic judgment — NEVER by phrase/word
// matching (that was the brittle, language-specific anti-pattern this replaces; see the retired
// dropConversationalIdentityGoals denylist).
type SubgoalKind int

const (
	// SubgoalTask is a genuine, verifiable task step. It is the safe default: any subgoal the
	// classifier does not CONFIDENTLY place in a conversational category stays a task, so a
	// classification gap only ever fails toward MORE verification, never less.
	SubgoalTask SubgoalKind = iota
	// SubgoalConversational is a self/agent identity, casual-chat, acknowledgement, or role-play
	// turn — never an executive-state subgoal, never a coverage obligation.
	SubgoalConversational
)

// TypedSubgoal pairs a derived subgoal with its classification. Non-task kinds are retained (not
// discarded) so an RCA can see why a fragment was excluded from coverage.
type TypedSubgoal struct {
	Text string
	Kind SubgoalKind
}

// conversationalIntents are the SemanticIntentClassifier categories that are not verifiable task
// steps. A subgoal the embedder confidently places in one of these is conversational.
var conversationalIntents = map[classify.Intent]bool{
	classify.IntentModelIdentity:   true,
	classify.IntentChat:            true,
	classify.IntentAcknowledgement: true,
	classify.IntentRolePlay:        true,
}

// subgoalKindForIntent maps a semantic-classifier verdict to a SubgoalKind. Only a CONFIDENT
// conversational verdict excludes a subgoal; an abstain (conf == 0 — the classifier's ambiguity
// sentinel) or any task-ish intent defaults to SubgoalTask (the safe, coverage-preserving
// direction). This is the deterministic, unit-testable part; the embedding accuracy behind the
// verdict is covered by the classifier's own calibration soak, not re-derived here.
func subgoalKindForIntent(intent classify.Intent, conf float64) SubgoalKind {
	if conf > 0 && conversationalIntents[intent] {
		return SubgoalConversational
	}
	return SubgoalTask
}

// classifySubgoals types each derived subgoal via the embedding intent classifier (semantic,
// language- and phrasing-robust — no string matching). Uses ClassifyIntent (cached centroids,
// background context) so callers without a context.Context can classify. A nil/unavailable
// classifier abstains and every subgoal defaults to SubgoalTask (fail-open toward more coverage).
func classifySubgoals(classifier *classify.SemanticIntentClassifier, goals []string) []TypedSubgoal {
	typed := make([]TypedSubgoal, 0, len(goals))
	for _, g := range goals {
		var intent classify.Intent
		var conf float64
		if classifier != nil {
			intent, conf = classifier.ClassifyIntent(g)
		}
		typed = append(typed, TypedSubgoal{
			Text: g,
			Kind: subgoalKindForIntent(intent, conf),
		})
	}
	return typed
}

// taskSubgoals returns just the SubgoalTask texts — the only kind that flows into executive-state
// population.
func taskSubgoals(typed []TypedSubgoal) []string {
	out := make([]string, 0, len(typed))
	for _, t := range typed {
		if t.Kind == SubgoalTask {
			out = append(out, t.Text)
		}
	}
	return out
}
