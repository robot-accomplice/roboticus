package pipeline

// SubgoalKind types a derived subgoal so executive-state population and the verifier coverage
// contract can treat it by kind. The untyped subgoal list was the root of the pronoun-scramble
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
	// WorldKnowledge marks a task subgoal the classifier CONFIDENTLY placed in
	// IntentQuestion — a general-knowledge question answerable from the model's
	// parametric knowledge (e.g. "how does TCP congestion control work"). Such a
	// subgoal's answer needs no RETRIEVED evidence, so the verifier must not fire
	// unsupported_subgoal on it and trigger a wasted full-prefill repair (Gate 2 /
	// foundation RCA CC-2 latency). Evidence-REQUIRING subgoals route to other intent
	// categories (IntentFinancialAction owns "what's my balance", IntentFileOperation
	// owns "read the config"), so IntentQuestion is a clean world-knowledge signal;
	// abstain leaves this false (require evidence — the safe, non-regressing default).
	WorldKnowledge bool
}

// conversationalIntents are the SemanticIntentClassifier categories that are not verifiable task
// steps. A subgoal the embedder confidently places in one of these is conversational.
var conversationalIntents = map[Intent]bool{
	IntentModelIdentity:   true,
	IntentChat:            true,
	IntentAcknowledgement: true,
	IntentRolePlay:        true,
}

// subgoalKindForIntent maps a semantic-classifier verdict to a SubgoalKind. Only a CONFIDENT
// conversational verdict excludes a subgoal; an abstain (conf == 0 — the classifier's ambiguity
// sentinel) or any task-ish intent defaults to SubgoalTask (the safe, coverage-preserving
// direction). This is the deterministic, unit-testable part; the embedding accuracy behind the
// verdict is covered by the classifier's own calibration soak, not re-derived here.
func subgoalKindForIntent(intent Intent, conf float64) SubgoalKind {
	if conf > 0 && conversationalIntents[intent] {
		return SubgoalConversational
	}
	return SubgoalTask
}

// classifySubgoals types each derived subgoal via the embedding intent classifier (semantic,
// language- and phrasing-robust — no string matching). Uses ClassifyIntent (cached centroids,
// background context) so callers without a context.Context can classify. A nil/unavailable
// classifier abstains and every subgoal defaults to SubgoalTask (fail-open toward more coverage).
func classifySubgoals(classifier *SemanticIntentClassifier, goals []string) []TypedSubgoal {
	typed := make([]TypedSubgoal, 0, len(goals))
	for _, g := range goals {
		var intent Intent
		var conf float64
		if classifier != nil {
			intent, conf = classifier.ClassifyIntent(g)
		}
		typed = append(typed, TypedSubgoal{
			Text:           g,
			Kind:           subgoalKindForIntent(intent, conf),
			WorldKnowledge: conf > 0 && intent == IntentQuestion,
		})
	}
	return typed
}

// worldKnowledgeSubgoals returns the set of TASK-subgoal texts the classifier confidently
// judged general-knowledge questions (Gate 2). The verifier reads this to treat those
// subgoals' answers as not requiring retrieved evidence. Empty when the classifier
// abstained on every goal — the safe default that preserves today's require-evidence
// behaviour (no regression to the entity/artifact/freshness/policy evidence demands).
func worldKnowledgeSubgoals(typed []TypedSubgoal) map[string]bool {
	var out map[string]bool
	for _, t := range typed {
		if t.Kind == SubgoalTask && t.WorldKnowledge {
			if out == nil {
				out = make(map[string]bool)
			}
			out[t.Text] = true
		}
	}
	return out
}

// taskSubgoals returns just the SubgoalTask texts — the only kind that flows into executive-state
// population and the verifier coverage contract.
func taskSubgoals(typed []TypedSubgoal) []string {
	out := make([]string, 0, len(typed))
	for _, t := range typed {
		if t.Kind == SubgoalTask {
			out = append(out, t.Text)
		}
	}
	return out
}
