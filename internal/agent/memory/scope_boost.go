// scope_boost.go applies soft scope constraints (ScopeBoost) after fusion. A boost raises the
// score of a row that carries the scope and removes nothing, so a failure here can only lose a
// preference, never leak a row. The hard privacy boundary is ScopeFilter, applied in SQL.

package memory

import (
	"context"
	"sort"
	"strings"

	"roboticus/internal/db"

	"github.com/rs/zerolog/log"
)

// DefaultScopeBoostMultiplier is the score factor for one matched boost constraint.
const DefaultScopeBoostMultiplier = 1.25

// ScopeBoostSummary is the trace-facing record of one boost pass.
type ScopeBoostSummary struct {
	Constraints  int  // boost constraints on the call
	Considered   int  // evidence items in the pass
	Touched      int  // items whose score was multiplied
	Unresolved   int  // items with no row identity to look up
	LookupFailed bool // the scope lookup failed, so nothing was boosted
}

// scopeRef names the memory row behind a piece of evidence, if it has one. A multi-row
// SourceID (comma-joined) names no single row.
func (e Evidence) scopeRef() (db.MemoryRef, bool) {
	layer, id := e.scopeLayer, e.scopeRowID
	if id == "" {
		layer, id = e.SourceTable, e.SourceID
	}
	if id == "" || strings.Contains(id, ",") || !db.IsMemoryScopeLayer(layer) {
		return db.MemoryRef{}, false
	}
	return db.MemoryRef{Layer: layer, ID: id}, true
}

func (mr *Retriever) scopeBoostMultiplier() float64 {
	if m := mr.config.Fusion.ScopeBoostMultiplier; m > 0 {
		return m
	}
	return DefaultScopeBoostMultiplier
}

// applyScopeBoost multiplies the fused score of each row once per boost constraint it carries,
// then stably re-sorts by score. One batched lookup covers the whole set. With no boost
// constraints the input is returned unchanged.
func (mr *Retriever) applyScopeBoost(ctx context.Context, fused []Evidence) ([]Evidence, ScopeBoostSummary) {
	boosts := scopeBoostsFrom(ctx)
	if len(boosts) == 0 || len(fused) == 0 || mr.store == nil {
		return fused, ScopeBoostSummary{}
	}
	sum := ScopeBoostSummary{Constraints: len(boosts), Considered: len(fused)}

	refs := make([]db.MemoryRef, 0, len(fused))
	refOf := make([]db.MemoryRef, len(fused))
	has := make([]bool, len(fused))
	for i, ev := range fused {
		ref, ok := ev.scopeRef()
		if !ok {
			sum.Unresolved++
			continue
		}
		refOf[i], has[i] = ref, true
		refs = append(refs, ref)
	}
	tags, err := db.NewMemoryScopeRepository(mr.store).ScopesForRefs(ctx, refs)
	if err != nil {
		log.Warn().Err(err).Msg("scope boost lookup failed; no boost applied")
		sum.LookupFailed = true
		return fused, sum
	}

	factor := mr.scopeBoostMultiplier()
	out := make([]Evidence, len(fused))
	copy(out, fused)
	for i := range out {
		if !has[i] {
			continue
		}
		have := make(map[db.Scope]struct{}, len(tags[refOf[i]]))
		for _, sc := range tags[refOf[i]] {
			have[sc] = struct{}{}
		}
		f := 1.0
		for _, b := range boosts {
			if _, ok := have[b]; ok {
				f *= factor
			}
		}
		if f == 1.0 {
			continue
		}
		out[i].FusionScopeFactor = f
		out[i].FusionScore *= f
		out[i].Score = out[i].FusionScore
		sum.Touched++
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].FusionScore > out[j].FusionScore })
	return out, sum
}

func annotateScopeBoost(ctx context.Context, sum ScopeBoostSummary) {
	tracer := retrievalTracerFromContext(ctx)
	if tracer == nil || sum.Constraints == 0 {
		return
	}
	tracer.Annotate("retrieval.scope.boost_constraints", sum.Constraints)
	tracer.Annotate("retrieval.scope.boost_considered", sum.Considered)
	tracer.Annotate("retrieval.scope.boost_touched", sum.Touched)
	tracer.Annotate("retrieval.scope.boost_unresolved", sum.Unresolved)
	tracer.Annotate("retrieval.scope.boost_lookup_failed", sum.LookupFailed)
}

// wrapTierEntriesWithRefs is wrapTierEntries plus the row identity of each line, for tiers that
// render text lines (episodic). ids are in line order. They attach only when the line count
// matches, because a row whose content spans lines would shift every later id; a mismatch
// attaches nothing and those lines are counted as unresolved by the boost.
func wrapTierEntriesWithRefs(tier MemoryTier, mode RetrievalMode, raw, layer string, ids []string) []Evidence {
	entries := wrapTierEntries(tier, mode, raw)
	if len(entries) != len(ids) {
		return entries
	}
	for i := range entries {
		entries[i].scopeLayer, entries[i].scopeRowID = layer, ids[i]
	}
	return entries
}
