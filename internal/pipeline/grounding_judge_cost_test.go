package pipeline

import (
	"context"
	"strings"
	"testing"
	"time"

	"roboticus/internal/llm"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// capturingObserver records what the judge reports about its own calls.
type capturingObserver struct {
	llm.InferenceObserver
	events []map[string]any
	types  []string
}

func (c *capturingObserver) RecordEvent(eventType, status, op, user string, details map[string]any) string {
	c.types = append(c.types, eventType)
	c.events = append(c.events, details)
	return ""
}

func (c *capturingObserver) RecordTimedEvent(eventType, status, op, user string, started time.Time, parent string, details map[string]any) string {
	return c.RecordEvent(eventType, status, op, user, details)
}

func (c *capturingObserver) IncrementSummaryCounter(string, int) {}
func (c *capturingObserver) SetSummaryField(string, any)         {}

// Every adjudication records what it COST, for every consumer.
//
// The judge is a model call on the turn's critical path, and until this it was
// the only one with no record of its own. The guard path recorded its
// consultations through the turn recorder; the draft-answer consumer added at
// 07a2eb64 recorded nothing, so the judge's contribution to a turn -- how often
// it was asked, how long it took, what it decided -- existed only as an
// inference indistinguishable from the turn's own.
//
// The cost of that gap was paid twice on 2026-08-10. A judge timeout cascade
// read as the TURN's route collapsing (route=deepseek, fallbacks=9), and then,
// after the fix, four successful consultations read as the judge never running
// at all -- because the only trace it left was a log line emitted on FAILURE, so
// success looked identical to absence. A component that is invisible when it
// works cannot be told from one that is not there.
func TestGroundingJudge_RecordsWhatEachConsultationCost(t *testing.T) {
	fake := &recordingJudgeLLM{}
	j := NewGroundingJudgeWithBudget(fake, "test/model", func(string) time.Duration { return time.Minute })

	obs := &capturingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)

	j.Adjudicate(ctx, GroundingJudgeInput{
		UserPrompt:  "apply to a job",
		Response:    "Navigated to the site.",
		GuardName:   "draft_answer",
		ToolResults: strings.Repeat("browser_read_page: page text. ", 500),
	})

	require.NotEmpty(t, obs.types, "an adjudication recorded nothing about itself")
	var details map[string]any
	for i, ty := range obs.types {
		if ty == "grounding_judge_consulted" {
			details = obs.events[i]
		}
	}
	require.NotNil(t, details, "expected a grounding_judge_consulted event, got %v", obs.types)

	assert.Equal(t, "draft_answer", details["guard_name"])
	assert.NotEmpty(t, details["outcome"], "the verdict must be recorded, not just the fact of asking")
	assert.Equal(t, "test/model", details["model"],
		"which model produced the verdict is part of the verdict: a 3B's judgement and a "+
			"cloud model's are not the same instrument")
	require.Contains(t, details, "prompt_bytes")
	assert.Greater(t, details["prompt_bytes"].(int), 0,
		"the payload size is the cost driver (measured: ~1KB -> 1.58s, 69,821 B -> 31.6s), so a "+
			"turn's judge tax cannot be understood without it")
	assert.Equal(t, true, details["evidence_truncated"],
		"whether the judge saw all the evidence or a bounded sample changes what its verdict means")
}

// A consultation the judge DECLINES still records, so a skip is distinguishable
// from never having been asked.
func TestGroundingJudge_RecordsASkippedConsultation(t *testing.T) {
	fake := &recordingJudgeLLM{}
	j := NewGroundingJudgeWithBudget(fake, "test/model", func(string) time.Duration { return time.Minute })
	j.WithSlowRoute(func(context.Context) bool { return true }, SkipOnSlowRoute)

	obs := &capturingObserver{}
	j.Adjudicate(llm.WithInferenceObserver(context.Background(), obs), GroundingJudgeInput{
		UserPrompt: "q", Response: "a", GuardName: "task_deferral",
	})

	require.NotEmpty(t, obs.types, "a declined adjudication left no trace, so it cannot be told from one never asked")
	assert.Equal(t, groundingOutcomeSkipped, obs.events[0]["outcome"])
}
