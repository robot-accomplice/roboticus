// reflection.go implements post-turn episode summarization (Layer 16).
//
// After each run, the agent should summarize what it tried, what worked,
// what failed, and what mattered. This turns one-off execution into learning.
//
// v1.0.5: heuristic reflection (no LLM needed).
// v1.1.0+: LLM-based reflection for richer episode summaries.

package memory

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
)

// ToolEvent captures a single tool invocation from a turn.
type ToolEvent struct {
	ToolName string
	Success  bool
	Duration time.Duration
}

// EpisodeSummary is a structured reflection on a completed turn.
//
// Milestone 8 enriches the summary beyond goal/actions/outcome so
// consolidation can promote reusable learnings into longer-term memory
// instead of only archiving episodes.
type EpisodeSummary struct {
	Goal                string        // what was being attempted
	Actions             []string      // tool names in order
	Outcome             string        // "success" / "partial" / "failure"
	Learnings           []string      // insights extracted
	Duration            time.Duration // total turn duration
	ModelUsed           string        // selected model for the turn, when known
	ReactTurns          int           // number of react turns for the final answer
	EvidenceRefs        []string      // content previews of evidence items that shaped the answer
	FailedHypotheses    []string      // hypotheses the agent walked back
	FixPatterns         []string      // tool sequences that succeeded after prior failures
	ErrorsSeen          []string      // error messages from failed tool calls
	GuardViolations     []string      // final guard violations applied to the answer
	GuardRetried        bool          // whether the turn required a guard-triggered retry
	ResultQuality       float64       // 0-1 blended signal: verifier pass + tool success rate
	VerifierPassed      bool          // whether the verifier passed the final answer
	VerifiedRecorded    int           // verified conclusions written into executive state
	QuestionsOpened     int           // unresolved questions opened for uncovered subgoals
	QuestionsResolved   int           // prior unresolved questions closed by this turn
	AssumptionsRecorded int           // assumptions written into executive state

	// Relations captures canonical (subject, relation, object) triples
	// extracted from the episode's text — assistant answer, learnings, and
	// evidence-ref content. These are the candidates M8 tallies across
	// successful, high-quality episodes for promotion into knowledge_facts.
	//
	// The triples are extracted by the same canonical-relation extractor
	// (extractKnowledgeFacts) the per-document semantic ingestion path uses,
	// so the relation vocabulary is identical across both paths and
	// `db.IsCanonicalGraphRelation` is the single write gate.
	Relations []EpisodeRelation

	// ToolOutcomes preserves, per tool call, WHICH tool ran and how it went. Actions already
	// records the tool names in order and ResultQuality already blends their success rate, but
	// between them the pairing is lost: which of those tools was the one that failed, and how long
	// each took.
	//
	// That pairing is the only input to the one fact about a tool that cannot be derived from the
	// tool surface — how well it performs a given kind of task. A tool's name, description and
	// schema are all declared and re-readable at any time; its efficacy is observable only by
	// running it, so discarding the observation means the only way to recover it is to spend more
	// turns rediscovering it. ToolEvent already carries exactly this at capture time and it was
	// being flattened away on every turn.
	ToolOutcomes []EpisodeToolOutcome

	// OutcomePatterns preserves reusable procedural knowledge with explicit
	// outcome polarity so later applied-learning retrieval can reuse what
	// worked, avoid what failed, and recognize mixed-result patterns instead
	// of flattening everything into positive-only learnings.
	OutcomePatterns []EpisodeOutcomePattern
}

// EpisodeRelation is a single canonical relation triple extracted from an
// episode's textual evidence. The shape mirrors `extractedFact` but is an
// exported type so the round-trip through episode_summary serialisation can
// be tested directly.
type EpisodeRelation struct {
	Subject  string
	Relation string
	Object   string
}

// EpisodeToolOutcome is one tool invocation's observed result within an episode: which tool,
// whether it worked, and how long it took. Durations are milliseconds so the record survives the
// JSON round-trip through episode_summary as a plain number.
type EpisodeToolOutcome struct {
	ToolName   string
	Success    bool
	DurationMs int64
}

// EpisodeOutcomePattern is a reusable procedural lesson observed in a turn.
// It carries the polarity of the experience (`success`, `failure`, `partial`),
// the kind of pattern (learning, fix_pattern, error_mode, failed_hypothesis),
// and the human-readable value preserved for future reuse.
type EpisodeOutcomePattern struct {
	Outcome string
	Kind    string
	Value   string
}

// Reflect produces a structured episode summary from turn data.
// Uses heuristic extraction — no LLM call needed.
func Reflect(userContent string, toolEvents []ToolEvent, turnDuration time.Duration) *EpisodeSummary {
	if userContent == "" && len(toolEvents) == 0 {
		return nil
	}

	summary := &EpisodeSummary{
		Duration: turnDuration,
	}

	// Goal: first sentence of user content, capped at 200 chars.
	summary.Goal = extractGoal(userContent)

	// Actions: tool names in execution order.
	for _, te := range toolEvents {
		summary.Actions = append(summary.Actions, te.ToolName)
	}

	// Outcome: based on tool success/failure ratio.
	successCount := 0
	failureCount := 0
	for _, te := range toolEvents {
		if te.Success {
			successCount++
		} else {
			failureCount++
		}
	}

	switch {
	case len(toolEvents) == 0:
		summary.Outcome = "conversation" // no tools used — pure dialogue
	case failureCount == 0:
		summary.Outcome = "success"
	case successCount == 0:
		summary.Outcome = "failure"
	default:
		summary.Outcome = "partial"
	}

	// Learnings: detect patterns worth noting.
	summary.Learnings = extractLearnings(toolEvents)

	log.Debug().
		Str("goal", summary.Goal).
		Str("outcome", summary.Outcome).
		Int("actions", len(summary.Actions)).
		Int("learnings", len(summary.Learnings)).
		Msg("reflection: episode summary generated")

	return summary
}

// FormatForStorage produces a compact text representation for episodic memory.
func (es *EpisodeSummary) FormatForStorage() string {
	var b strings.Builder
	b.WriteString("Goal: ")
	b.WriteString(es.Goal)
	b.WriteString(" | Outcome: ")
	b.WriteString(es.Outcome)

	if len(es.Actions) > 0 {
		b.WriteString(" | Actions: ")
		b.WriteString(strings.Join(es.Actions, " → "))
	}
	if len(es.Learnings) > 0 {
		b.WriteString(" | Learnings: ")
		b.WriteString(strings.Join(es.Learnings, "; "))
	}
	if len(es.FailedHypotheses) > 0 {
		b.WriteString(" | FailedHypotheses: ")
		b.WriteString(strings.Join(es.FailedHypotheses, "; "))
	}
	if len(es.FixPatterns) > 0 {
		b.WriteString(" | FixPatterns: ")
		b.WriteString(strings.Join(es.FixPatterns, "; "))
	}
	if len(es.EvidenceRefs) > 0 {
		b.WriteString(" | EvidenceRefs: ")
		b.WriteString(strings.Join(es.EvidenceRefs, " | "))
	}
	if len(es.ErrorsSeen) > 0 {
		b.WriteString(" | Errors: ")
		b.WriteString(strings.Join(es.ErrorsSeen, "; "))
	}
	if es.ModelUsed != "" {
		b.WriteString(" | Model: ")
		b.WriteString(es.ModelUsed)
	}
	if es.ReactTurns > 0 {
		b.WriteString(" | ReactTurns: ")
		b.WriteString(strconv.Itoa(es.ReactTurns))
	}
	if len(es.GuardViolations) > 0 {
		b.WriteString(" | GuardViolations: ")
		b.WriteString(strings.Join(es.GuardViolations, "; "))
	}
	if es.GuardRetried {
		b.WriteString(" | GuardRetried: yes")
	}
	if es.VerifiedRecorded > 0 {
		b.WriteString(" | ExecutiveVerified: ")
		b.WriteString(strconv.Itoa(es.VerifiedRecorded))
	}
	if es.QuestionsOpened > 0 {
		b.WriteString(" | ExecutiveQuestionsOpened: ")
		b.WriteString(strconv.Itoa(es.QuestionsOpened))
	}
	if es.QuestionsResolved > 0 {
		b.WriteString(" | ExecutiveQuestionsResolved: ")
		b.WriteString(strconv.Itoa(es.QuestionsResolved))
	}
	if es.AssumptionsRecorded > 0 {
		b.WriteString(" | ExecutiveAssumptions: ")
		b.WriteString(strconv.Itoa(es.AssumptionsRecorded))
	}
	if len(es.Relations) > 0 {
		// Wire format is `subject||relation||object` per triple, joined by
		// "; " between triples. The "||" separator avoids collisions with
		// the existing "; " and " | " separators used elsewhere in this
		// summary line so parsing stays unambiguous.
		var triples []string
		for _, rel := range es.Relations {
			triples = append(triples, rel.Subject+"||"+rel.Relation+"||"+rel.Object)
		}
		b.WriteString(" | Relations: ")
		b.WriteString(strings.Join(triples, "; "))
	}
	if len(es.OutcomePatterns) > 0 {
		var patterns []string
		for _, pat := range es.OutcomePatterns {
			if strings.TrimSpace(pat.Outcome) == "" || strings.TrimSpace(pat.Kind) == "" || strings.TrimSpace(pat.Value) == "" {
				continue
			}
			patterns = append(patterns, pat.Outcome+"||"+pat.Kind+"||"+pat.Value)
		}
		if len(patterns) > 0 {
			b.WriteString(" | OutcomePatterns: ")
			b.WriteString(strings.Join(patterns, "; "))
		}
	}
	if es.ResultQuality > 0 {
		b.WriteString(" | Quality: ")
		b.WriteString(formatQuality(es.ResultQuality))
	}
	if es.Duration > 0 {
		b.WriteString(" | Duration: ")
		b.WriteString(es.Duration.Round(time.Second).String())
	}
	return b.String()
}

// JSON returns the structured episode summary for machine-consumable storage.
func (es *EpisodeSummary) JSON() string {
	if es == nil {
		return ""
	}
	b, err := json.Marshal(es)
	if err != nil {
		return ""
	}
	return string(b)
}

// ParseEpisodeSummaryJSON reconstructs an EpisodeSummary from stored JSON.
func ParseEpisodeSummaryJSON(raw string) (*EpisodeSummary, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var summary EpisodeSummary
	if err := json.Unmarshal([]byte(raw), &summary); err != nil {
		return nil, err
	}
	return &summary, nil
}

// EpisodeInput carries the extra context the enriched reflection needs
// beyond the original user content and tool events.
