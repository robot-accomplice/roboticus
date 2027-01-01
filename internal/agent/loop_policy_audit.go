// Code organization: part of package agent, split from loop_dispatch.go (~500-line cap).
// Persistence of authority decisions: what the policy engine refused, and why.
package agent

import (
	"context"
	"encoding/json"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agent/policy"
	"roboticus/internal/core"
	"roboticus/internal/db"
)

type policyDecisionAuditContext struct {
	Authority             string   `json:"authority"`
	ClaimSources          []string `json:"claim_sources,omitempty"`
	Ceiling               string   `json:"ceiling,omitempty"`
	ThreatDowngraded      bool     `json:"threat_downgraded,omitempty"`
	SenderUnauthenticated bool     `json:"sender_unauthenticated,omitempty"`
	Channel               string   `json:"channel,omitempty"`
}

func buildPolicyDecisionContextJSON(session *Session) string {
	if session == nil {
		return ""
	}
	ctxObj := policyDecisionAuditContext{
		Authority: session.Authority.String(),
		Channel:   session.Channel,
	}
	if claim := session.SecurityClaim; claim != nil {
		ctxObj.Ceiling = claim.Ceiling.String()
		ctxObj.ThreatDowngraded = claim.ThreatDowngraded
		ctxObj.SenderUnauthenticated = claim.SenderUnauthenticated
		if len(claim.Sources) > 0 {
			ctxObj.ClaimSources = make([]string, 0, len(claim.Sources))
			for _, src := range claim.Sources {
				ctxObj.ClaimSources = append(ctxObj.ClaimSources, src.String())
			}
		}
	}
	encoded, err := json.Marshal(ctxObj)
	if err != nil {
		return ""
	}
	return string(encoded)
}

// recordPolicyDecision writes the denial and its resolved authority context to
// the policy_decisions accountability trail (KOP-205).
func (l *Loop) recordPolicyDecision(ctx context.Context, session *Session, toolName string, decision policy.DecisionResult) {
	if l.store == nil {
		return
	}
	contextJSON := buildPolicyDecisionContextJSON(session)
	err := db.NewPolicyRepository(l.store).RecordDecisionWithContext(
		ctx, core.TurnIDFromCtx(ctx), toolName, "deny", decision.Rule, decision.Reason, contextJSON,
	)
	if err != nil {
		log.Warn().Err(err).Str("tool", toolName).Msg("failed to persist policy decision")
	}
}
