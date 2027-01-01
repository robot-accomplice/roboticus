// cron_side_effects.go decides whether a failed cron run is safe to retry.
//
// THE DEFECT (KOP-100 (#334)): a cron job's automatic retry re-runs the ENTIRE agentic turn, including any
// side-effecting tool calls that already succeeded in the failed attempt. The ReAct loop can send an
// email and THEN fail on a later step -- a guard trip, a provider error, a context overflow, a
// dropped connection -- and the worker treated any non-nil error as retryable, rescheduling the whole
// job up to MaxRetries (default 3) with backoff. A job that sends a mail and then trips a guard sends
// that mail up to four times.
//
// PresetCron sets DedupTracking:false with the comment "scheduler guarantees uniqueness". That
// guarantee covers concurrent lease HOLDERS, not sequential RETRIES. It also sets
// SessionResolution:SessionDedicated, so each attempt gets a brand-new session with no memory of what
// the previous one already did.
//
// THE RULE: at-most-once for anything that touched the outside world. If a side-effecting tool
// committed, the failure is terminal for that run -- surfaced to the operator, not retried. That is
// the same at-most-once discipline the approval reconciler already applies.
//
// It is deliberately NOT a list of tool names. Naming send_email and send_message would protect the
// two tools in front of whoever wrote this and leave every future one exposed, which is the defect
// class this release exists to stop. The classification comes from the live registry: RiskDangerous
// is already defined as "Writes data, executes code", every tool declares its own, and plugin tools
// synced at runtime are included for free.
//
// The narrower alternative -- idempotency keys threaded through the actuating paths so a replayed
// call is deduped -- is more complete and is tracked separately in KOP-110 (#344). Until that exists, refusing
// to replay is the only honest option: sending a second email is not recoverable.
package daemon

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/rs/zerolog/log"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/db"
	"roboticus/internal/pipeline/turndiag"
	"roboticus/internal/schedule"
)

// sideEffectingToolNames returns the tools whose successful execution makes a turn unsafe to replay,
// read from the live registry so the set tracks reality rather than a copy of it.
func sideEffectingToolNames(reg *agenttools.Registry) []string {
	if reg == nil {
		return nil
	}
	var names []string
	for _, t := range reg.List() {
		if t.Risk() == agenttools.RiskDangerous {
			names = append(names, t.Name())
		}
	}
	sort.Strings(names)
	return names
}

// committedSideEffects returns which side-effecting tools SUCCEEDED in the given turn.
//
// It reads tool_calls, the recorded state, rather than trusting an in-memory flag: the question is
// asked on a failure path, and an in-memory flag is exactly the thing a panic, a cancelled context,
// or a partially-unwound stack loses. If the turn id is unknown the answer is "cannot tell", which
// the caller must treat as unsafe.
func committedSideEffects(ctx context.Context, store *db.Store, turnID string, dangerous []string) ([]string, error) {
	if store == nil || strings.TrimSpace(turnID) == "" || len(dangerous) == 0 {
		return nil, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(dangerous)), ",")
	args := make([]any, 0, len(dangerous)+1)
	args = append(args, turnID)
	for _, n := range dangerous {
		args = append(args, n)
	}
	rows, err := store.QueryContext(ctx, fmt.Sprintf(
		`SELECT DISTINCT tool_name FROM tool_calls
		  WHERE turn_id = ? AND tool_name IN (%s)
		    AND COALESCE(status,'') IN ('success','ok','')`, placeholders), args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var committed []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		committed = append(committed, name)
	}
	sort.Strings(committed)
	return committed, rows.Err()
}

// markUnsafeToRetry inspects a failed cron run and, when a side-effecting tool already committed,
// wraps the error so the worker dead-letters the job instead of replaying the turn.
//
// A run that failed BEFORE a session existed (validation, injection defense, dedup) carries no turn
// identity and cannot have committed anything, so it stays retryable -- which is the whole point of
// keeping retries for the failures that deserve them.
func (d *Daemon) markUnsafeToRetry(ctx context.Context, jobName string, runErr error) error {
	if runErr == nil {
		return nil
	}
	_, turnID, ok := turndiag.TurnIdentity(runErr)
	if !ok || turnID == "" {
		return runErr
	}
	dangerous := sideEffectingToolNames(d.tools)
	committed, err := committedSideEffects(ctx, d.store, turnID, dangerous)
	if err != nil {
		// The probe itself failed, so whether a side effect committed is UNKNOWN. Refuse the retry:
		// an unnecessary dead-letter costs the operator one look, a wrong retry costs a second email.
		log.Warn().Err(err).Str("job", jobName).Str("turn_id", turnID).
			Msg("cron: could not determine whether a side-effecting tool committed; refusing to retry")
		return fmt.Errorf("%w: side-effect probe failed for turn %s: %v", schedule.ErrSideEffectCommitted, turnID, err)
	}
	if len(committed) == 0 {
		return runErr
	}
	log.Error().Str("job", jobName).Str("turn_id", turnID).Strs("committed", committed).
		Msg("cron: a side-effecting tool already committed in the failed attempt; the job will NOT be retried (a replay would repeat it). Review and re-run manually.")
	return fmt.Errorf("%w (%s): %w", schedule.ErrSideEffectCommitted, strings.Join(committed, ","), runErr)
}
