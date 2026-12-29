package memory

import (
	"context"
	"fmt"
	"strings"

	"kopos/internal/core"
	"kopos/internal/llm"
)

// ServiceDistiller implements LLMDistiller by calling the LLM service to
// distill episodic memory groups into semantic facts during consolidation.
// This is the production adapter that backs the LLMDistiller interface.
type ServiceDistiller struct {
	LLMSvc *llm.Service
}

// Distill sends the episodic entries to the LLM with a distillation prompt
// and returns the model's single-sentence knowledge extraction.
func (d *ServiceDistiller) Distill(ctx context.Context, entries []string) (string, error) {
	if d.LLMSvc == nil {
		return "", fmt.Errorf("LLM service not available")
	}

	var prompt strings.Builder
	prompt.WriteString("You are a memory consolidation system. Given these related events from an agent's history, ")
	prompt.WriteString("distill the single most important lesson or fact in one clear sentence. ")
	prompt.WriteString("Output ONLY the distilled fact, nothing else.\n\nEvents:\n")
	for i, e := range entries {
		fmt.Fprintf(&prompt, "%d. %s\n", i+1, e)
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
		Model:       d.LLMSvc.MaintenanceModel(),
		AgentRole:   "subagent",
		Messages:    []llm.Message{{Role: "user", Content: prompt.String()}},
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
