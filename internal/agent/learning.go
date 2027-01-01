package agent

import (
	"context"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

// LearningExtractor detects recurring tool-call procedures from turn history.
type LearningExtractor struct {
	minSeqLength int // minimum tool-call sequence length to consider (default 3)
}

// NewLearningExtractor creates a LearningExtractor.
func NewLearningExtractor() *LearningExtractor {
	return &LearningExtractor{
		minSeqLength: 3,
	}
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

	var successful []string
	for _, c := range calls {
		if c.Success {
			successful = append(successful, c.ToolName)
		}
	}
	if len(successful) < le.minSeqLength {
		return nil
	}

	seqCounts := make(map[string]int)
	for i := 0; i <= len(successful)-le.minSeqLength; i++ {
		key := strings.Join(successful[i:i+le.minSeqLength], core.GlyphArrow)
		seqCounts[key]++
	}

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
