// scope_context.go carries per-call scope constraints through retrieval on context.Context, the
// same pattern (and for the same reason) as intents_context.go: the Retriever is shared across
// concurrent turns, so per-call state must travel with the call, not live on the struct.
//
// A constraint is either a FILTER or a BOOST:
//
//	ScopeFilter  a hard AND. A row that does not carry the scope is excluded, and a row with no
//	             scope tags is excluded too. This is the privacy boundary (an executive
//	             assistant's principal scope): no ranking path may return what a filter removed.
//	ScopeBoost   a soft preference. A row that carries the scope scores higher; no row is removed.
//
// The engine attaches no meaning to any scope kind. With no constraints on the context, retrieval
// is unchanged.

package memory

import (
	"context"
	"strings"

	"roboticus/internal/db"
)

// ScopeMode says how a constraint is applied.
type ScopeMode int

const (
	// ScopeFilter is a hard requirement: rows without the scope are excluded.
	ScopeFilter ScopeMode = iota
	// ScopeBoost is a soft preference: rows with the scope are ranked higher.
	ScopeBoost
)

// String names the mode for traces and logs.
func (m ScopeMode) String() string {
	if m == ScopeBoost {
		return "boost"
	}
	return "filter"
}

// ScopeConstraint is one scope plus how retrieval applies it.
type ScopeConstraint struct {
	db.Scope
	Mode ScopeMode
}

type scopesKey struct{}

// WithScopes returns ctx carrying constraints for the current retrieval call. Constraints add to
// any already on ctx. No constraints returns ctx unchanged.
func WithScopes(ctx context.Context, constraints ...ScopeConstraint) context.Context {
	if len(constraints) == 0 {
		return ctx
	}
	merged := append(append([]ScopeConstraint(nil), ScopesFrom(ctx)...), constraints...)
	return context.WithValue(ctx, scopesKey{}, merged)
}

// ScopesFrom returns the constraints set by WithScopes, or nil.
func ScopesFrom(ctx context.Context) []ScopeConstraint {
	if ctx == nil {
		return nil
	}
	v, _ := ctx.Value(scopesKey{}).([]ScopeConstraint)
	return v
}

// scopesOfMode returns the scopes of the constraints with the given mode.
func scopesOfMode(ctx context.Context, mode ScopeMode) []db.Scope {
	var out []db.Scope
	for _, c := range ScopesFrom(ctx) {
		if c.Mode == mode {
			out = append(out, c.Scope)
		}
	}
	return out
}

// ScopeFiltersFrom returns the hard-filter scopes on ctx.
func ScopeFiltersFrom(ctx context.Context) []db.Scope { return scopesOfMode(ctx, ScopeFilter) }

// scopeBoostsFrom returns the soft-boost scopes on ctx.
func scopeBoostsFrom(ctx context.Context) []db.Scope { return scopesOfMode(ctx, ScopeBoost) }

// scopeClause is the filter fragment for a query on one memory table: " AND EXISTS (...)" per
// filter constraint, and its args. It is "" when ctx carries no filter. alias is the table alias
// used in the query (for example "sm"); the row id is alias.id.
func scopeClause(ctx context.Context, layer, alias string) (string, []any) {
	return db.ScopeFilterClause(layer, alias+".id", ScopeFiltersFrom(ctx))
}

// scopeLabels renders scopes as "kind:id" strings for metrics and traces. It returns nil for no
// scopes, so an unscoped call records nothing.
func scopeLabels(scopes []db.Scope) []string {
	if len(scopes) == 0 {
		return nil
	}
	out := make([]string, len(scopes))
	for i, s := range scopes {
		out[i] = s.Kind + ":" + s.ID
	}
	return out
}

// annotateScopeConstraints records the constraints applied to a retrieval call on the tracer.
func annotateScopeConstraints(ctx context.Context, filters, boosts []string) {
	tracer := retrievalTracerFromContext(ctx)
	if tracer == nil || len(filters)+len(boosts) == 0 {
		return
	}
	tracer.Annotate("retrieval.scope.filters", strings.Join(filters, ","))
	tracer.Annotate("retrieval.scope.boosts", strings.Join(boosts, ","))
}
