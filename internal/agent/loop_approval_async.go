// Code organization: part of package agent, split from loop_dispatch.go by responsibility (~500-line cap).
// Async (yield-resume) approval-id derivation: how a gated tool call is keyed to an operator approval.
package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// asyncApprovalID keys an async approval on the session, a content hash of the exact gated call
// (tool name + arguments), AND the turn id. The turn id closes the cross-turn approval-REUSE
// double-exec (ABORT AD-14): the in-memory Approved status is sticky for the daemon's uptime, so
// without a per-invocation discriminator a LATER turn's byte-identical call to the same tool reused
// a prior approval and executed a gated (irreversible) action with zero re-review. Including turn_id
// makes a different turn key to a different id -> fresh approval required. Different arguments still
// key differently too (the cp-3a invariant). It deliberately does NOT key a FRESH call on the
// model-supplied tool_call_id (text-recovered calls get "text_<name>", unique per tool NAME not per
// invocation). The SAME suspended call, on RESUME, does NOT recompute this id: the reconciler seeds
// the call with tc.ID = ResumeToolCallIDPrefix+<original id>, and resolveAsyncApprovalID reads that
// original id back from tc.ID and matches the operator's stored approval — which is precisely why
// turn_id (absent from the approval row) can now be part of the fresh-call key without breaking resume.
func asyncApprovalID(sessionID, toolName, args, turnID string) string {
	sum := sha256.Sum256([]byte(toolName + "\x00" + args + "\x00" + turnID))
	return sessionID + ":" + hex.EncodeToString(sum[:16])
}

// resolveAsyncApprovalID returns the approval id for a gated call. A RESUME-seeded call carries the
// ORIGINAL approval id verbatim in its tool_call_id (ResumeToolCallIDPrefix+id), so the resumed turn
// matches the stored approval regardless of its own (fresh) turn id. A FRESH call derives a
// per-turn-unique id (asyncApprovalID with turn_id), so it can never reuse a prior turn's approval.
func resolveAsyncApprovalID(ctx context.Context, tc llm.ToolCall, sessionID, toolName, execArgs string) string {
	if strings.HasPrefix(tc.ID, ResumeToolCallIDPrefix) {
		return strings.TrimPrefix(tc.ID, ResumeToolCallIDPrefix)
	}
	return asyncApprovalID(sessionID, toolName, execArgs, core.TurnIDFromCtx(ctx))
}
