// Code organization: part of package pipeline, split from pipeline_gaps.go (~500-line cap).
package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"kopos/internal/db"
	"kopos/internal/errbus"
	"kopos/internal/llm"
	"kopos/internal/textutil"

	"github.com/rs/zerolog/log"
)

// ── Quality Gate ────────────────────────────────────────────────────────────
// Matches Rust's evaluate_output_heuristic: checks delegation output quality.

// QualityVerdict indicates whether output is acceptable.
type QualityVerdict int

const (
	QualityPass QualityVerdict = iota
	QualityRetry
)

// QualityResult holds the output quality evaluation.
type QualityResult struct {
	Verdict QualityVerdict
	Score   int
	Reason  string
}

// evaluateOutputQuality checks delegation output for common quality issues.
// Matches Rust's 5-check heuristic with scoring.
func evaluateOutputQuality(output, taskDescription string) QualityResult {
	output = strings.TrimSpace(output)

	// Check 1: Empty or too short.
	if len(output) < 20 {
		return QualityResult{QualityRetry, 10, "response too short"}
	}

	// Check 2: Placeholder patterns.
	lower := strings.ToLower(output)
	placeholders := []string{"[insert", "[your", "lorem ipsum", "placeholder", "example here", "todo"}
	for _, p := range placeholders {
		if strings.Contains(lower, p) {
			return QualityResult{QualityRetry, 20, "contains placeholder content"}
		}
	}

	// Check 3: Hollow leads (filler without substance).
	hollowLeads := []string{"i'll help", "great question", "sure thing", "absolutely", "of course"}
	for _, h := range hollowLeads {
		if strings.HasPrefix(lower, h) && len(output) < 200 {
			return QualityResult{QualityRetry, 30, "hollow lead without substance"}
		}
	}

	// Check 4: Disproportionately short for complex task.
	taskWords := len(strings.Fields(taskDescription))
	outputWords := len(strings.Fields(output))
	if taskWords >= 15 && outputWords < 30 {
		return QualityResult{QualityRetry, 35, "output too brief for task complexity"}
	}

	// Check 5: Substantiveness scoring.
	score := 50
	if outputWords > 200 {
		score = 85
	} else if outputWords > 80 {
		score = 75
	} else if outputWords > 40 {
		score = 60
	}
	// Bonus for structured output.
	if strings.Contains(output, "\n") || strings.Contains(output, "```") ||
		strings.Contains(output, "- ") || strings.Contains(output, "1.") {
		score += 10
	}
	if score > 100 {
		score = 100
	}

	if score >= 50 {
		return QualityResult{QualityPass, score, ""}
	}
	return QualityResult{QualityRetry, score, "low substantiveness score"}
}

// ── Prefer Local Model ──────────────────────────────────────────────────────
// Matches Rust's prefer_local_model: scan fallbacks for a local provider.
//
// findLocalModel and findAgencyLocalRoute deliberately SELECT the override
// target by provider HEALTH (Status().State == 0 / closed), not by RouteIsLocal:
// they choose WHICH local provider a turn binds to, and the gate
// EffectiveRouteIsLocal then reads that selected override — so the selector and
// the gate cannot disagree on a given turn (the F28 divergence is closed at the
// gate, not here). Selecting an unhealthy provider would only bind a turn to a
// dead route, so health is the correct selection predicate here. Documented-
// intentional second predicate, NOT a silent third routing path (Auditor
// residual, 2026-06-27).
func (p *Pipeline) findLocalModel() string {
	if p.llmSvc == nil {
		return ""
	}
	healthyLocal := make(map[string]bool)
	for _, ps := range p.llmSvc.Status() {
		if ps.IsLocal && ps.State == 0 { // 0 = closed (healthy)
			healthyLocal[ps.Name] = true
		}
	}
	if len(healthyLocal) == 0 {
		return ""
	}
	// Prefer the operator's configured primary or fallback route when it is a healthy local
	// provider, rather than picking an arbitrary unconfigured local default (e.g. sglang).
	candidates := append([]string{p.llmSvc.Primary()}, p.llmSvc.Fallbacks()...)
	for _, spec := range candidates {
		spec = strings.TrimSpace(spec)
		if spec == "" || !p.llmSvc.RouteIsLocal(spec) {
			continue
		}
		prov, _, _ := strings.Cut(spec, "/")
		if healthyLocal[prov] {
			return spec
		}
	}
	for _, ps := range p.llmSvc.Status() {
		if ps.IsLocal && ps.State == 0 {
			return ps.Name
		}
	}
	return ""
}

// findAgencyLocalRoute returns the EXPLICIT bundled-llama.cpp routing spec
// ("bundled-llama.cpp/<gguf>") when that host is a healthy local route, so
// autonomous/agency turns bind to the exact free local route instead of a generic
// local provider NAME whose provider->model resolution is unverified. The explicit
// "provider/model" override also bypasses the router's capability-evidence gate
// (which otherwise ignores the bundled chat route as "no runtime evidence for TOOL_USE"),
// which is what we want for agency turns: run free local, never paid cloud. Falls
// back to the generic local pick when the bundled host is not the healthy local
// route. (Agency requirement: route agency turns to llm.SidecarChatRoutingSpec().)
func (p *Pipeline) findAgencyLocalRoute() string {
	if p.llmSvc == nil {
		return ""
	}
	for _, ps := range p.llmSvc.Status() {
		if ps.Name == llm.SidecarChatProviderName && ps.IsLocal && ps.State == 0 {
			return llm.SidecarChatRoutingSpec()
		}
	}
	return p.findLocalModel()
}

// ── Shortcut Cost Recording ─────────────────────────────────────────────────
// Matches Rust's record_cost for shortcuts: 0 tokens, "shortcut" variant marker.

func (p *Pipeline) recordShortcutCost(ctx context.Context, turnID, sessionID, channel string) {
	if p.store == nil {
		return
	}
	if _, err := p.store.ExecContext(ctx,
		`INSERT INTO inference_costs (id, model, provider, tokens_in, tokens_out, cost, tier, turn_id, created_at)
		 VALUES (?, 'shortcut', 'shortcut', 0, 0, 0.0, 'shortcut', ?, datetime('now'))`,
		db.NewID(), turnID,
	); err != nil {
		p.errBus.ReportIfErr(err, "pipeline", "record_shortcut_cost", errbus.SevWarning)
	}
}

// ── Context Checkpointing ───────────────────────────────────────────────────
// Matches Rust's periodic context checkpoint in post_turn_ingest.

const checkpointIntervalTurns = 10
const checkpointRetentionCount = 3

// maybeCheckpoint saves a context checkpoint if the turn count hits the interval.
func (p *Pipeline) maybeCheckpoint(ctx context.Context, session *Session, turnID string) {
	if p.store == nil {
		return
	}
	cp := p.currentSettings().Checkpoint
	if !cp.Enabled {
		return
	}
	interval := cp.IntervalTurns
	if interval <= 0 {
		interval = checkpointIntervalTurns
	}

	turnCount := session.TurnCount()
	if turnCount == 0 || turnCount%interval != 0 {
		return
	}

	// Collect system messages as memory summary.
	var summaryParts []string
	for _, m := range session.Messages() {
		if m.Role == "system" {
			summaryParts = append(summaryParts, m.Content)
		}
	}
	memorySummary := strings.Join(summaryParts, "\n---\n")
	if len(memorySummary) > 2000 {
		memorySummary = textutil.TruncateBytes(memorySummary, 2000)
	}

	// Last message as digest.
	digest := ""
	msgs := session.Messages()
	if len(msgs) > 0 {
		digest = msgs[len(msgs)-1].Content
		if len(digest) > 500 {
			digest = textutil.TruncateBytes(digest, 500)
		}
	}

	// Memory-summary hash for checkpoint versioning (NOT the assembled system prompt;
	// the assembled-prompt hash lives in the system_prompt_assembled diagnostic).
	h := sha256.Sum256([]byte(memorySummary))
	memorySummaryHash := hex.EncodeToString(h[:8])

	repo := db.NewCheckpointRepository(p.store)
	err := repo.SaveRecord(ctx, db.CheckpointRecord{
		SessionID:          session.ID,
		MemorySummaryHash:  memorySummaryHash,
		MemorySummary:      memorySummary,
		ConversationDigest: digest,
		TurnCount:          turnCount,
	})
	if err != nil {
		log.Warn().Err(err).Str("session", session.ID).Int("turn", turnCount).Msg("checkpoint save failed")
		return
	}
	if _, err := repo.DeleteOld(ctx, checkpointRetentionCount); err != nil {
		log.Warn().Err(err).Str("session", session.ID).Int("turn", turnCount).Msg("checkpoint prune failed")
		return
	}
	log.Debug().
		Str("session", session.ID).
		Int("turn", turnCount).
		Int("interval", interval).
		Int("retained", checkpointRetentionCount).
		Msg("context checkpoint saved")
}
