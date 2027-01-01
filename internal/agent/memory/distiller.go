package memory

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// ErrTrivialDistillCluster reports that every entry in a distillation cluster
// was empty or pure tool-error noise, so no LLM call was made.
var ErrTrivialDistillCluster = errors.New("distillation skipped: trivial or error-only cluster")

const distillSystemPrompt = "You are a memory consolidation system. Given related events from an agent's history, " +
	"distill the single most important lesson or fact in one clear sentence. " +
	"Output ONLY the distilled fact, nothing else."

// ServiceDistiller implements Distiller using the roboticus LLM Service.
type ServiceDistiller struct {
	LLMSvc        *llm.Service
	MaxEventChars int // 0 = core.DefaultCurationMaxDistillEventChars
}

// Distill calls the LLM service with the given episodic entries
// and returns the model's single-sentence knowledge extraction.
func (d *ServiceDistiller) Distill(ctx context.Context, entries []string) (string, error) {
	if d.LLMSvc == nil {
		return "", fmt.Errorf("LLM service not available")
	}
	if isTrivialDistillCluster(entries) {
		return "", ErrTrivialDistillCluster
	}

	maxChars := d.MaxEventChars
	if maxChars <= 0 {
		maxChars = core.DefaultCurationMaxDistillEventChars
	}

	var userPrompt strings.Builder
	userPrompt.WriteString("Events:\n")
	for i, e := range entries {
		fmt.Fprintf(&userPrompt, "%d. %s\n", i+1, truncateDistillEntry(e, maxChars))
	}

	// APPROVED OFF-PIPELINE LLM CALLER: memory consolidation distills recorded
	// history into a one-sentence fact for storage. It is maintenance over
	// already-captured data, not agent-turn inference, and has no guard-chain
	// requirements. See the off-pipeline LLM caller registry in ARCHITECTURE.md.
	// Pin to the maintenance (local primary) route + subagent role: distillation is maintenance
	// over already-captured data, and this context-free Complete would otherwise let the
	// complexity router re-decide onto a cloud fallback (foundation RCA CC-4). An empty primary
	// (unconfigured/test) leaves Model empty, preserving prior behavior.
	callCtx := ctx
	if strings.TrimSpace(core.LLMCallerFromCtx(callCtx)) == "" {
		callCtx = core.WithLLMCaller(callCtx, "memory_distillation")
	}
	callCtx = llm.WithCostSource(callCtx, "background", "memory_distillation")
	resp, err := d.LLMSvc.Complete(callCtx, &llm.Request{
		Model:     d.LLMSvc.MaintenanceModel(),
		AgentRole: "subagent",
		Messages: []llm.Message{
			{Role: "system", Content: distillSystemPrompt},
			{Role: "user", Content: userPrompt.String()},
		},
		MaxTokens:   100,
		NoReasoning: true,
		NoEscalate:  true,
	})
	if err != nil {
		return "", fmt.Errorf("distillation inference failed: %w", err)
	}
	result := strings.TrimSpace(resp.Content)
	if result == "" {
		return "", fmt.Errorf("distillation returned empty response")
	}
	return result, nil
}

func truncateDistillEntry(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if maxRunes > 0 && len(runes) > maxRunes {
		return strings.TrimSpace(string(runes[:maxRunes])) + "..."
	}
	return s
}

var trivialDistillNoiseMarkers = []string{
	"no emails found",
	"no matches found",
	"http 403",
	"http 404",
	"http 500",
	"http 502",
	"http 503",
	"request unsuccessful",
	"access denied",
}

func isTrivialDistillEntry(entry string) bool {
	low := strings.ToLower(strings.TrimSpace(entry))
	if low == "" {
		return true
	}
	for _, marker := range trivialDistillNoiseMarkers {
		if strings.Contains(low, marker) {
			return true
		}
	}
	return false
}

func isTrivialDistillCluster(entries []string) bool {
	if len(entries) == 0 {
		return true
	}
	for _, e := range entries {
		if !isTrivialDistillEntry(e) {
			return false
		}
	}
	return true
}
