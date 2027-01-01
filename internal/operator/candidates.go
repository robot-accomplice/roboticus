// Package operator holds operator-identity domain logic: detecting and ranking
// the operator's own channel identities from session history, so onboarding can
// capture them (security.operator_sender_ids) without the operator hand-editing
// IDs. The detection is host-side (the person running the daemon/CLI is the
// operator), distinct from any channel-originated "claim" which would be
// hijackable.
package operator

import (
	"context"
	"database/sql"
	"sort"
	"strings"

	"roboticus/internal/core"
)

// sessionQuerier is the minimal slice of *db.Store that DetectCandidates needs,
// kept as an interface so detection is testable without a full store.
type sessionQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// DetectCandidates queries session history for the agent and returns the ranked
// operator channel-identity candidates. Thin glue over RankCandidates (the
// ranking/parsing logic is unit-tested separately).
func DetectCandidates(ctx context.Context, q sessionQuerier, agentID string) ([]Candidate, error) {
	rows, err := q.QueryContext(ctx,
		// sessions.updated_at is INTEGER epoch ms since migration 199, and LastActive is
		// compared lexically when candidates are ranked. The milliseconds are rendered as
		// RFC3339 in SQL, which sorts correctly as text. The conversion stays in the query so
		// this package keeps its sessionQuerier-only coupling to storage.
		`SELECT scope_key, COUNT(*) AS sessions,
		        COALESCE(strftime('%Y-%m-%dT%H:%M:%SZ', MAX(updated_at) / 1000, 'unixepoch'), '') AS last_active
		 FROM sessions WHERE agent_id = ? GROUP BY scope_key`,
		agentID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var activity []ScopeKeyActivity
	for rows.Next() {
		var a ScopeKeyActivity
		if err := rows.Scan(&a.ScopeKey, &a.Sessions, &a.LastActive); err != nil {
			continue
		}
		activity = append(activity, a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return RankCandidates(activity), nil
}

// channelPlatforms are the human messaging channels whose scope keys identify a
// real operator/sender. Non-channel scopes (agency, api, a2a, bare agent) are
// not operator identities.
var channelPlatforms = map[string]bool{
	"telegram": true, "discord": true, "slack": true, "whatsapp": true, "signal": true,
	"email": true, "matrix": true, "voice": true, "web": true,
}

// scopeModes are the optional leading scope-mode segments a scope key may carry
// before the platform (session.scope_mode). Built from the single source
// core.ValidSessionScopeModes() so this set, the config validator, and the UI
// schema (configstate knownEnums) cannot drift.
var scopeModes = func() map[string]bool {
	m := make(map[string]bool, len(core.ValidSessionScopeModes()))
	for _, mode := range core.ValidSessionScopeModes() {
		m[mode] = true
	}
	return m
}()

// ParseChannelScopeKey extracts (platform, senderID) from a session scope key,
// reporting ok=false for non-channel scopes. Scope keys are built as
// "platform:id" (pipeline) and may carry a leading scope-mode segment
// ("peer:platform:id"). senderID is the remainder after the platform, so
// colon-bearing IDs (e.g. emails) are preserved.
func ParseChannelScopeKey(scopeKey string) (platform, senderID string, ok bool) {
	parts := strings.Split(scopeKey, ":")
	if len(parts) >= 2 && channelPlatforms[parts[0]] {
		return parts[0], strings.Join(parts[1:], ":"), true
	}
	if len(parts) >= 3 && scopeModes[parts[0]] && channelPlatforms[parts[1]] {
		return parts[1], strings.Join(parts[2:], ":"), true
	}
	return "", "", false
}

// ScopeKeyActivity is a per-scope-key activity row (sessions count + last active)
// as queried from the sessions table, the input to RankCandidates.
type ScopeKeyActivity struct {
	ScopeKey   string
	Sessions   int
	LastActive string
}

// Candidate is a detected operator channel identity, aggregated across scope-key
// variants of the same (platform, senderID).
type Candidate struct {
	Platform   string
	SenderID   string
	Sessions   int
	LastActive string
}

// RankCandidates parses channel scope keys, aggregates by (platform, senderID)
// across scope-mode variants, drops non-channel scopes, and ranks by session
// count (desc) then most-recent activity (desc) — so the operator's dominant
// channel identity surfaces first for the claim flow.
func RankCandidates(rows []ScopeKeyActivity) []Candidate {
	type key struct{ platform, senderID string }
	agg := map[key]*Candidate{}
	for _, r := range rows {
		platform, senderID, ok := ParseChannelScopeKey(r.ScopeKey)
		if !ok {
			continue
		}
		k := key{platform, senderID}
		c, exists := agg[k]
		if !exists {
			c = &Candidate{Platform: platform, SenderID: senderID}
			agg[k] = c
		}
		c.Sessions += r.Sessions
		if r.LastActive > c.LastActive {
			c.LastActive = r.LastActive
		}
	}
	out := make([]Candidate, 0, len(agg))
	for _, c := range agg {
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Sessions != out[j].Sessions {
			return out[i].Sessions > out[j].Sessions
		}
		if out[i].LastActive != out[j].LastActive {
			return out[i].LastActive > out[j].LastActive
		}
		return out[i].SenderID < out[j].SenderID
	})
	return out
}
