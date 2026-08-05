// Code organization: part of package agent, split from loop_dispatch.go (~500-line cap).
// Persistence of authority decisions: what the policy engine refused, and why.
package agent

import (
	"context"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agent/policy"
	"roboticus/internal/core"
	"roboticus/internal/db"
)

// recordPolicyDecision writes the denial to the policy_decisions accountability trail.
//
// That trail had a schema, a repository, an HTTP audit route, a retention policy classified as
// "authority/policy decision records; accountability trail", and hygiene age rules -- and no
// writer anywhere in production. Every one of those surfaces was serving an empty table, so the
// audit route answered "no policy decisions" for a system that had been denying tool calls all
// along. A record nobody writes is worse than an absent one: it reads as evidence of nothing
// having happened.
//
// Denials only. An allow decision is the overwhelmingly common case and recording every one would
// turn an accountability trail into a firehose that buries the entries it exists to preserve; the
// tool_calls ledger already records what DID run.
//
// Failure to record is logged and swallowed. The denial itself has already been enforced and
// returned to the model; losing its audit row must not additionally fail the turn.
func (l *Loop) recordPolicyDecision(ctx context.Context, toolName string, decision policy.DecisionResult) {
	if l.store == nil {
		return
	}
	err := db.NewPolicyRepository(l.store).RecordDecision(
		ctx, core.TurnIDFromCtx(ctx), toolName, "deny", decision.Rule, decision.Reason,
	)
	if err != nil {
		log.Warn().Err(err).Str("tool", toolName).Msg("failed to persist policy decision")
	}
}
