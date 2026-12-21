package agent

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/rs/zerolog/log"

	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/internal/textutil"
)

// LearnedPattern captures a recurring behaviour pattern extracted from agent turns.
type LearnedPattern struct {
	ID           string
	Pattern      string
	Source       string
	SuccessCount int
	FailureCount int
}

// LearningExtractor extracts patterns and synthesizes procedures from tool sequences.
type LearningExtractor struct {
	patterns     map[string]*LearnedPattern
	minSeqLength int // minimum tool-call sequence length to consider (default 3)
}

// NewLearningExtractor creates a LearningExtractor.
func NewLearningExtractor() *LearningExtractor {
	return &LearningExtractor{
		patterns:     make(map[string]*LearnedPattern),
		minSeqLength: 3,
	}
}

// ExtractFromTurn analyses a turn and its tool results, returning discovered patterns.
func (le *LearningExtractor) ExtractFromTurn(turnContent string, toolResults []string, success bool) []LearnedPattern {
	var extracted []LearnedPattern
	for _, result := range toolResults {
		if success && len(result) > 0 {
			extracted = append(extracted, LearnedPattern{
				Pattern:      "successful_tool_use",
				Source:       truncateForLearning(turnContent, 100),
				SuccessCount: 1,
			})
		}
	}
	if strings.Contains(strings.ToLower(turnContent), "how to") {
		extracted = append(extracted, LearnedPattern{
			Pattern: "procedural_query",
			Source:  truncateForLearning(turnContent, 100),
		})
	}
	return extracted
}

// Register stores a pattern under its ID for outcome tracking.
func (le *LearningExtractor) Register(p LearnedPattern) {
	le.patterns[p.ID] = &p
}

// RecordOutcome increments success or failure counters for a registered pattern.
func (le *LearningExtractor) RecordOutcome(patternID string, success bool) {
	p, ok := le.patterns[patternID]
	if !ok {
		return
	}
	if success {
		p.SuccessCount++
	} else {
		p.FailureCount++
	}
}

// SuccessRate returns the fraction of successful outcomes for a registered pattern.
func (le *LearningExtractor) SuccessRate(patternID string) float64 {
	p, ok := le.patterns[patternID]
	if !ok {
		return 0
	}
	total := p.SuccessCount + p.FailureCount
	if total == 0 {
		return 0
	}
	return float64(p.SuccessCount) / float64(total)
}

// ProcedureStep represents a single step in a tool-call sequence for procedure detection.
type ProcedureStep struct {
	Input    string
	Output   string
	ToolName string
	Success  bool
}

// LearnedProcedure is a validated multi-step procedure extracted from history.
type LearnedProcedure struct {
	Name         string
	Description  string
	ToolSequence []string
	SuccessRatio float64
	Steps        []ProcedureStep
	// occurrences and key carry the ranking inputs so the comparison against a later candidate uses
	// the same values that selected this one. Unexported: they are selection bookkeeping, not part
	// of what a learned procedure means to a consumer.
	occurrences int
	key         string
}

// ToolCallRecord represents a single tool invocation for procedure detection.
type ToolCallRecord struct {
	ToolName string
	Success  bool
	Input    string
}

// Procedure is a candidate multi-step procedure detected from tool-call sequences.
type Procedure struct {
	Steps []string // ordered tool names
	Count int      // how many times this sequence appeared
}

// DetectCandidateProcedures finds recurring successful tool-call sequences.
// Uses a sliding window of minSeqLength over the chronological tool-call history.
func (le *LearningExtractor) DetectCandidateProcedures(calls []ToolCallRecord) []Procedure {
	if len(calls) < le.minSeqLength {
		return nil
	}

	// Extract only successful calls.
	var successful []string
	for _, c := range calls {
		if c.Success {
			successful = append(successful, c.ToolName)
		}
	}
	if len(successful) < le.minSeqLength {
		return nil
	}

	// Count sequences of length minSeqLength.
	seqCounts := make(map[string]int)
	for i := 0; i <= len(successful)-le.minSeqLength; i++ {
		key := strings.Join(successful[i:i+le.minSeqLength], core.GlyphArrow)
		seqCounts[key]++
	}

	// Return sequences that appeared 2+ times.
	var procedures []Procedure
	for key, count := range seqCounts {
		if count >= 2 {
			procedures = append(procedures, Procedure{
				Steps: strings.Split(key, core.GlyphArrow),
				Count: count,
			})
		}
	}
	return procedures
}

// SynthesizeSkillMarkdown generates a SKILL.md file from a detected procedure.
func SynthesizeSkillMarkdown(proc Procedure) string {
	name := strings.Join(proc.Steps, "-")
	var b strings.Builder
	fmt.Fprintf(&b, "---\n")
	fmt.Fprintf(&b, "name: %s\n", name)
	fmt.Fprintf(&b, "type: instruction\n")
	fmt.Fprintf(&b, "priority: 50\n")
	fmt.Fprintf(&b, "triggers:\n")
	fmt.Fprintf(&b, "  keywords: [%s]\n", strings.Join(proc.Steps, ", "))
	fmt.Fprintf(&b, "---\n\n")
	fmt.Fprintf(&b, "# Learned Procedure: %s\n\n", name)
	fmt.Fprintf(&b, "This procedure was automatically learned from %d successful executions.\n\n", proc.Count)
	fmt.Fprintf(&b, "## Steps\n\n")
	for i, step := range proc.Steps {
		fmt.Fprintf(&b, "%d. Execute `%s`\n", i+1, step)
	}
	return b.String()
}

// PersistLearnedSkill writes a learned procedure to the learned_skills table.
func PersistLearnedSkill(ctx context.Context, store *db.Store, proc Procedure) {
	name := strings.Join(proc.Steps, "-")
	stepsJSON := `["` + strings.Join(proc.Steps, `","`) + `"]`

	_, err := store.ExecContext(ctx,
		`INSERT INTO learned_skills (id, name, steps_json, priority, success_count)
		 VALUES (?, ?, ?, 50, ?)
		 ON CONFLICT(name) DO UPDATE SET
		     success_count = success_count + excluded.success_count,
		     priority = min(100, priority + 5)`,
		db.NewID(), name, stepsJSON, proc.Count,
	)
	if err != nil {
		log.Warn().Err(err).Str("skill", name).Msg("failed to persist learned skill")
	}
}

// ReinforceLearning adjusts learned skill priorities based on outcomes.
func ReinforceLearning(ctx context.Context, store *db.Store, skillName string, success bool) {
	if success {
		if _, err := store.ExecContext(ctx,
			`UPDATE learned_skills SET success_count = success_count + 1,
			 priority = min(100, priority + 2) WHERE name = ?`, skillName); err != nil {
			log.Warn().Err(err).Str("skill", skillName).Msg("failed to reinforce skill success")
		}
	} else {
		if _, err := store.ExecContext(ctx,
			`UPDATE learned_skills SET failure_count = failure_count + 1,
			 priority = max(0, priority - 5) WHERE name = ?`, skillName); err != nil {
			log.Warn().Err(err).Str("skill", skillName).Msg("failed to reinforce skill failure")
		}
	}
}

// DetectProcedure uses a sliding window algorithm to find recurring successful
// tool-call sequences in history. It caps input to the last 200 calls to prevent
// quadratic blowup, filters single-tool repetitions, and only returns procedures
// meeting the configured MinSuccessRatio threshold.
func (le *LearningExtractor) DetectProcedure(history []ProcedureStep) *LearnedProcedure {
	// Cap input to prevent quadratic blowup.
	const maxHistory = 200
	if len(history) > maxHistory {
		history = history[len(history)-maxHistory:]
	}

	minLen := le.minSeqLength
	maxLen := minLen * 2

	// Track the best candidate across all window sizes.
	var best *LearnedProcedure

	for winSize := minLen; winSize <= maxLen; winSize++ {
		if len(history) < winSize {
			break
		}

		type candidate struct {
			steps        []ProcedureStep
			successCount int
			totalCount   int
		}
		candidates := make(map[string]*candidate)

		for i := 0; i <= len(history)-winSize; i++ {
			window := history[i : i+winSize]

			// Noise filter: skip windows where all steps use the same tool.
			if isSingleToolRepetition(window) {
				continue
			}

			key := windowKey(window)

			c, ok := candidates[key]
			if !ok {
				c = &candidate{steps: window}
				candidates[key] = c
			}
			c.totalCount++

			successes := 0
			for _, s := range window {
				if s.Success {
					successes++
				}
			}
			ratio := float64(successes) / float64(len(window))
			if ratio >= le.successRatio() {
				c.successCount++
			}
		}

		// Iterate the candidates in a deterministic order (KOP-121 (#355)). This and betterProcedure'''s final
		// key discriminator are REDUNDANT -- each alone yields a deterministic result, which mutation
		// confirmed. Both are kept: the comparator is load-bearing (correct under any iteration) and
		// the sort makes the determinism visible without reasoning about map order. betterProcedure'''s
		// totality is tested directly, since this loop cannot fail while the other half holds.
		//
		// This ranged over the map directly, so two patterns of equal length and equal success ratio
		// tie-broke on Go's randomised map iteration: the learned procedure differed between runs on
		// identical input. It is then persisted by PersistLearnedSkill and reinforced, so a coin
		// flip became durable state -- and the agent's learned behaviour depended on which way it
		// landed.
		//
		// Equal-length equal-ratio ties are the COMMON case, not an edge one: any agent that has
		// repeated several workflows successfully has more than one candidate at ratio 1.0.
		keys := make([]string, 0, len(candidates))
		for k := range candidates {
			keys = append(keys, k)
		}
		sort.Strings(keys)

		for _, k := range keys {
			c := candidates[k]
			if c.successCount < 2 {
				continue
			}

			ratio := float64(c.successCount) / float64(c.totalCount)
			if ratio < le.successRatio() {
				continue
			}

			// Ranking, most significant first. OCCURRENCES lead: a 3-step sequence seen fifty times
			// is a stronger procedure than a 6-step one seen twice, and length-first ranked them the
			// other way round. Length breaks a frequency tie (a longer sequence carries more of the
			// workflow), ratio breaks a length tie, and the candidate key -- the tool sequence
			// itself -- breaks the rest, which is what makes the result reproducible.
			if best == nil || betterProcedure(c.successCount, len(c.steps), ratio, k, best) {
				toolSeq := make([]string, len(c.steps))
				for i, s := range c.steps {
					toolSeq[i] = s.ToolName
				}

				best = &LearnedProcedure{
					Name:         strings.Join(toolSeq, "-"),
					Description:  fmt.Sprintf("Learned %d-step procedure (%d occurrences)", len(toolSeq), c.successCount),
					ToolSequence: toolSeq,
					SuccessRatio: ratio,
					Steps:        c.steps,
					occurrences:  c.successCount,
					key:          k,
				}
			}
		}
	}

	return best
}

// successRatio returns the configured minimum success ratio, defaulting to 0.7.
func (le *LearningExtractor) successRatio() float64 {
	// Default 0.7 matches LearningConfig.MinSuccessRatio default.
	return 0.7
}

// isSingleToolRepetition returns true if every step in the window uses the same tool.
func isSingleToolRepetition(steps []ProcedureStep) bool {
	if len(steps) == 0 {
		return true
	}
	first := steps[0].ToolName
	for _, s := range steps[1:] {
		if s.ToolName != first {
			return false
		}
	}
	return true
}

// windowKey builds a string key from a slice of ProcedureSteps for deduplication.
func windowKey(steps []ProcedureStep) string {
	names := make([]string, len(steps))
	for i, s := range steps {
		names[i] = s.ToolName
	}
	return strings.Join(names, core.GlyphArrow)
}

func truncateForLearning(s string, maxVal int) string {
	if len(s) <= maxVal {
		return s
	}
	return textutil.TruncateBytes(s, maxVal)
}

// betterProcedure reports whether a candidate outranks the incumbent, as a TOTAL order.
//
// Every tier is decided before the next is consulted, and the final tier is the candidate key (the
// tool sequence), which is unique per candidate -- so there is no pair of candidates the comparison
// cannot separate. That is what makes DetectProcedure reproducible: without a final discriminator,
// equal candidates would still resolve by whichever happened to be visited first.
func betterProcedure(occurrences, steps int, ratio float64, key string, incumbent *LearnedProcedure) bool {
	switch {
	case occurrences != incumbent.occurrences:
		return occurrences > incumbent.occurrences
	case steps != len(incumbent.Steps):
		return steps > len(incumbent.Steps)
	case ratio != incumbent.SuccessRatio:
		return ratio > incumbent.SuccessRatio
	default:
		return key < incumbent.key
	}
}
