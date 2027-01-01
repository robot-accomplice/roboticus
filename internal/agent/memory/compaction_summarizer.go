// APPROVED OFF-PIPELINE LLM CALLER: optional KOP-298 compaction digest chaff summarizer (default off; background budget source).
package memory

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"roboticus/internal/compaction"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
)

const compactionSummaryTimeout = 20 * time.Second

// llmChaffSummarizer adapts an llm.Completer to compaction.ChaffSummarizer using an
// optional cheap summary model (falling back to the main route when model is empty).
type llmChaffSummarizer struct {
	completer llm.Completer
	model     string
}

func (s *llmChaffSummarizer) Summarize(ctx context.Context, chaff string) (string, error) {
	if s == nil || s.completer == nil || strings.TrimSpace(chaff) == "" {
		return "", nil
	}
	callCtx, cancel := context.WithTimeout(
		llm.WithCostSource(core.WithLLMCaller(ctx, "compaction_digest"), llm.CostSourceBackground, "compaction_digest"),
		compactionSummaryTimeout,
	)
	defer cancel()

	temp := 0.1
	req := &llm.Request{
		Model: s.model,
		Messages: []llm.Message{
			{
				Role:    "system",
				Content: "Compress the provided conversation context into concise bullet points. Preserve goals, decisions, progress, and next steps. Do not invent facts.",
			},
			{
				Role:    "user",
				Content: chaff,
			},
		},
		MaxTokens:   256,
		Temperature: &temp,
		NoReasoning: true,
		NoEscalate:  true,
	}
	resp, err := s.completer.Complete(callCtx, req)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(resp.Content), nil
}

// buildCompactionStructuredContext gathers executive state and any previous digest
// summary for iterative compaction (KOP-298).
func (mm *Manager) buildCompactionStructuredContext(ctx context.Context, sessionID string) compaction.StructuredContext {
	var sc compaction.StructuredContext
	if mm.store == nil || sessionID == "" {
		return sc
	}

	if prevRec, err := db.NewSessionDigestRepository(mm.store).LoadLatest(ctx, sessionID); err == nil && prevRec != nil && prevRec.DigestMessagesJSON != "" {
		var prevMsgs []llm.Message
		if json.Unmarshal([]byte(prevRec.DigestMessagesJSON), &prevMsgs) == nil {
			sc.PreviousDigest = compaction.ExtractStructuredSummary(prevMsgs)
		}
	}

	execState, err := mm.LoadExecutiveState(ctx, sessionID, "")
	if err != nil || execState == nil || execState.IsEmpty() {
		return sc
	}
	if len(execState.Plans) > 0 {
		sc.Goal = strings.TrimSpace(execState.Plans[0].Content)
		for _, p := range execState.Plans[1:] {
			if t := strings.TrimSpace(p.Content); t != "" {
				sc.Progress = append(sc.Progress, t)
			}
		}
	}
	for _, d := range execState.DecisionCheckpoints {
		if t := strings.TrimSpace(d.Content); t != "" {
			sc.Decisions = append(sc.Decisions, t)
		}
	}
	for _, q := range execState.UnresolvedQuestions {
		if t := strings.TrimSpace(q.Content); t != "" {
			sc.NextSteps = append(sc.NextSteps, t)
		}
	}
	for _, c := range execState.StoppingCriteria {
		if t := strings.TrimSpace(c.Content); t != "" {
			sc.NextSteps = append(sc.NextSteps, t)
		}
	}
	return sc
}
