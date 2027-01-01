// Code organization: part of package daemon, split from daemon_adapters.go (~500-line cap).
package daemon

import (
	"context"
	"strings"

	"roboticus/internal/agent"
	"roboticus/internal/agent/memory"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/pipeline/classify"
	"roboticus/internal/session"
)

// ---------------------------------------------------------------------------
// Adapter types: bridge concrete agent types to pipeline interfaces.
// These are private wiring glue — not reusable outside the composition root.
// ---------------------------------------------------------------------------

// injectionAdapter wraps *agent.InjectionDetector → pipeline.InjectionChecker.
type injectionAdapter struct {
	det *agent.InjectionDetector
}

func (a *injectionAdapter) CheckInput(text string) core.ThreatScore {
	return a.det.CheckInput(text)
}

func (a *injectionAdapter) Sanitize(text string) string {
	return a.det.Sanitize(text)
}

func (a *injectionAdapter) StripInboundControlMarkers(text string) string {
	return a.det.StripInboundControlMarkers(text)
}

// retrieverAdapter wraps *memory.Retriever → pipeline.MemoryRetriever.
// retrieverAdapter classifies each retrieval query so memory routing can weight by intent.
//
// intent is the semantic classifier: this adapter used to classify by SUBSTRING MATCHING alone
// (pipeline.NewIntentRegistry), so a query mentioning "balance" was routed as a financial action
// regardless of meaning. nil makes ClassifyIntentSemanticFirst abstain (chat, zero confidence).
type retrieverAdapter struct {
	r      *memory.Retriever
	intent *classify.SemanticIntentClassifier
}

func (a *retrieverAdapter) Retrieve(ctx context.Context, sessionID, query string, budget int) string {
	if a.r == nil {
		return ""
	}
	// Per-request intent classification travels via context value —
	// never a field on the shared *Retriever. Pre-v1.0.6 this adapter
	// called a.r.SetIntents(...) before Retrieve, which mutated state on
	// a struct shared across concurrent turns and could bleed intents
	// from one request into another's routing plan.
	if strings.TrimSpace(query) != "" {
		intent, conf := classify.ClassifyIntentSemanticFirst(ctx, a.intent, query)
		ctx = memory.WithIntents(ctx, []memory.IntentSignal{{
			Label:      string(intent),
			Confidence: conf,
		}})
	}
	return a.r.Retrieve(ctx, sessionID, query, budget)
}

// ingestorAdapter wraps *memory.Manager → pipeline.Ingestor.
type ingestorAdapter struct {
	m *memory.Manager
}

func (a *ingestorAdapter) IngestTurn(ctx context.Context, session *session.Session) {
	a.m.IngestTurn(ctx, session)
}

// RunCompactionDigest forwards the optional pipeline.CompactionDigester capability to
// the wrapped Manager (A3 — activate the compaction Engine in prod). Without this
// method the pipeline's `ingestor.(CompactionDigester)` assertion silently fails and
// the Engine never runs (0 digests) — the capability was swallowed by this adapter.
func (a *ingestorAdapter) RunCompactionDigest(ctx context.Context, sessionID string) {
	a.m.RunCompactionDigest(ctx, sessionID)
}

// resolveToolSearchConfig translates the operator-facing core.ToolSearchConfig
// into the agent-local agenttools.ToolSearchConfig used at ranking time.
// Zero-valued fields fall back to the package default so a partially-filled
// TOML section still gets sensible knobs without the operator having to
// redeclare every value.
func resolveToolSearchConfig(c core.ToolSearchConfig) agenttools.ToolSearchConfig {
	d := agenttools.DefaultToolSearchConfig()

	topK := c.TopK
	if topK <= 0 {
		topK = d.TopK
	}
	tokenBudget := c.TokenBudget
	if tokenBudget <= 0 {
		tokenBudget = d.TokenBudget
	}
	alwaysInclude := c.AlwaysInclude
	if alwaysInclude == nil {
		alwaysInclude = d.AlwaysInclude
	}

	return agenttools.ToolSearchConfig{
		TopK:                topK,
		TokenBudget:         tokenBudget,
		AlwaysInclude:       alwaysInclude,
		CatalogDescMaxRunes: c.CatalogDescMaxRunes,
	}
}
