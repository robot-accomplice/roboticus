// Code organization: part of package daemon, split from daemon_handlers.go by responsibility
// (answering a pending approval in the chat that asked for it) to honor the ~500-line cap.
package daemon

import (
	"context"
	"fmt"
	"strings"

	"github.com/rs/zerolog/log"

	"kopos/internal/approvalstate"
	"kopos/internal/channel"
	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/internal/pipeline"
)

// handleInboundApprovalDecision authorizes and applies a parsed approval answer in the DAEMON
// layer, the same split /grant and /admit use: the connector recognizes the answer, the daemon
// checks authority and writes the decision.
//
// WHY IT EXISTS. A gated call asked a question in the operator's own chat. Before this, the only
// way to answer was the approvals view, so the operator had to leave the conversation they were
// already in to answer a question they had just been asked. Measured on loyd 2026-11-23: the
// request expired after the full approvals.timeout_seconds of 900 and the agent reported a
// timeout, because no answer could arrive on the channel that asked. Forcing a second channel on
// a known operator is not allowed (Jon, 2026-11-23).
//
// IT IS NOT A SECOND DECISION PATH. It finds the pending row, rehydrates it, and then calls the
// same ApprovalManager.Approve/Deny the API calls. The approvers list, the status transition, the
// persisted row and the resume reconciler are all unchanged.
//
// It returns the reply to send, or "" when the message is not an answer to anything and must
// reach the model as a normal turn.
func (d *Daemon) handleInboundApprovalDecision(ctx context.Context, msg channel.InboundMessage, claim *pipeline.ChannelClaimContext, decision channel.ApprovalDecision, qualifier string) string {
	if d.approvalMgr == nil || d.store == nil {
		return ""
	}
	repo := db.NewApprovalsRepository(d.store)
	rows, err := repo.ListPending(ctx)
	if err != nil {
		log.Error().Err(err).Msg("approval decision: could not read the pending queue")
		return "" // not an answer we can act on; let the message reach the model
	}
	// AUTHORITY. Resolve from the OPERATOR's configured policy, exactly as /admit does, so an
	// allowlisted operator is recognized and a stranger is not. It is resolved BEFORE the queue is
	// filtered, because who the sender is decides which requests they may see at all.
	isOperator := pipeline.ResolveSecurityClaim(
		pipeline.AuthorityChannel, claim, core.ClaimSecurityConfigFromConfig(d.cfg)).Authority == core.AuthorityOperator

	mine := pendingForRequester(rows, msg.Platform, msg.SenderID)

	// AN OPERATOR MAY ALSO DECIDE A REQUEST SOMEBODY ELSE MADE, BUT ONLY BY ITS REQUEST ID.
	//
	// The notice for a non-operator requester goes to the operator's own chat, so the operator must
	// be able to answer it there. Without this they would have to open the approvals view, which is
	// the second channel this whole change removes.
	//
	// THE ID, NOT THE TOOL NAME. A tool name is not unique over time. The operator reads a notice,
	// the request it names is decided or times out, a NEW request for the same tool arrives, and the
	// late answer then decides a call the operator never read. The request id is the nonce that
	// closes that window: approvalNoticeText prints it, and it names exactly one row for ever. The
	// tool name still disambiguates the operator's OWN rows below, where the answer can only mean
	// the question their own suspended turn just asked.
	// A CALL SOMEBODY ELSE ASKED FOR IS STILL THE OPERATOR'S TO DECIDE.
	//
	// Nothing is waiting on the operator's own turn, but the gate sent them the question, so they
	// must be able to answer it where they read it. They answer with a bare yes when one call is
	// waiting, or with the code ambiguousApprovalReply prints when more than one is.
	//
	// This replaces the request id. The id was the only token that named such a call, and a chat
	// bubble must not carry one (Jon, 2026-11-23). The cost is a timing window: a call can time
	// out between the question and a bare yes, and a new call then takes that answer. The window
	// is small, only a configured operator reaches this code, and the reply names the tool it
	// runs, so the operator sees at once if it was not the one they meant.
	namedByID := false
	if len(mine) == 0 && isOperator {
		if qualifier == "" {
			mine = rows
		} else {
			mine = pendingWithHandle(rows, qualifier)
			namedByID = len(mine) > 0
		}
	}
	if len(mine) == 0 {
		// Nothing is waiting on this person, so "yes" is an ordinary word. Fall through to the
		// model rather than consuming the message.
		return ""
	}
	// An answer may NAME the call it decides, by request id or by tool name. The id is tried
	// first: ambiguousApprovalReply asks for the id, so an operator answering that question about
	// their own queue arrives here with one, and a tool-name match alone would reject it. A
	// qualifier that names no waiting request makes the message ordinary text ("no thanks for the
	// help"), so it reaches the model untouched.
	if qualifier != "" && !namedByID {
		named := pendingWithHandle(mine, qualifier)
		if len(named) == 0 {
			named = pendingNamedBy(mine, qualifier)
		}
		if len(named) == 0 {
			return ""
		}
		mine = named
	}

	if !isOperator {
		// Rule 14: a boundary probe must leave a trail. The bypass let this message reach the
		// daemon precisely so it could be authorized here.
		log.Warn().Str("platform", msg.Platform).Str("sender", msg.SenderID).
			Msg("approval decision: refused, sender is not an operator")
		return "Refused: only an operator can decide an approval."
	}

	if len(mine) > 1 {
		// AMBIGUITY IS NOT GUESSED. Deciding the wrong request would run a tool the operator
		// did not mean to run, which is the exact harm the gate exists to prevent.
		return ambiguousApprovalReply(mine)
	}
	row := mine[0]
	operator := fmt.Sprintf("operator_chat:%s:%s", msg.Platform, msg.SenderID)

	// Rehydrate the row. After a restart the in-memory map is empty, so the decision would be
	// refused as "not found" even though the request is live in the database. This is the same
	// one rehydration point the operator surfaces call, so the parse of the stored timestamp and
	// the shape of a restored request are decided once.
	d.approvalMgr.RestorePendingApproval(approvalstate.PendingApproval{
		ID: row.ID, ToolName: row.ToolName, ToolInput: row.ToolInput, SessionID: row.SessionID,
		RequesterSenderID: row.RequesterSenderID, RequesterPlatform: row.RequesterPlatform,
		TimeoutAt: row.TimeoutAt,
	})

	if decision == channel.ApprovalDecisionDeny {
		if err := d.approvalMgr.Deny(row.ID, operator, "denied in chat by the operator"); err != nil {
			log.Warn().Err(err).Str("approval_id", row.ID).Msg("approval decision: deny refused")
			return fmt.Sprintf("I could not record that: %v", err)
		}
		log.Info().Str("approval_id", row.ID).Str("tool", row.ToolName).Str("decided_by", operator).
			Msg("approval denied in chat")
		return fmt.Sprintf("Understood. I will not run %s.", row.ToolName)
	}
	if err := d.approvalMgr.Approve(row.ID, operator); err != nil {
		log.Warn().Err(err).Str("approval_id", row.ID).Msg("approval decision: approve refused")
		return fmt.Sprintf("I could not record that: %v", err)
	}
	log.Info().Str("approval_id", row.ID).Str("tool", row.ToolName).Str("decided_by", operator).
		Msg("approval approved in chat")
	// The reconciler resumes the suspended turn and the agent reports the outcome itself. Saying
	// more here would put framework words where the agent's own words belong.
	return fmt.Sprintf("Approved. Running %s now.", row.ToolName)
}

// pendingForRequester keeps the pending rows this sender's own turn created.
//
// WHY the requester and not the operator: the question was asked because THIS person's turn
// stopped at a gated call. Matching on the requester keeps an operator's "yes" attached to their
// own suspended turn and never to somebody else's.
func pendingForRequester(rows []db.ApprovalRow, platform, senderID string) []db.ApprovalRow {
	var mine []db.ApprovalRow
	for _, r := range rows {
		if r.RequesterSenderID == "" {
			continue // unknown requester (a row predating migration 091); never assume it is this one
		}
		if r.RequesterSenderID == senderID && r.RequesterPlatform == platform {
			mine = append(mine, r)
		}
	}
	return mine
}

// pendingNamedBy keeps the rows whose tool name the answer named.
//
// The match is on the tool name only. The operator reads the tool name in the question, so it is
// the one token they can repeat exactly, and an exact match cannot select the wrong call.
func pendingNamedBy(rows []db.ApprovalRow, qualifier string) []db.ApprovalRow {
	want := strings.ToLower(strings.TrimSpace(qualifier))
	var named []db.ApprovalRow
	for _, r := range rows {
		if strings.ToLower(r.ToolName) == want {
			named = append(named, r)
		}
	}
	return named
}

// pendingWithID keeps the one row the answer named by its request id.
//
// The match is EXACT on the whole id. A prefix match would grow a second, looser way to name a
// request, and the id exists precisely so that one answer names one row. The id is not a secret:
// it is already in the notice the operator read, and the caller has checked operator authority
// before this runs.
func pendingWithID(rows []db.ApprovalRow, qualifier string) []db.ApprovalRow {
	want := strings.ToLower(strings.TrimSpace(qualifier))
	for _, r := range rows {
		if strings.ToLower(r.ID) == want {
			return []db.ApprovalRow{r}
		}
	}
	return nil
}

// approvalHandleLen is the number of characters a waiting call's code shows. Four hex characters
// separate any realistic number of calls waiting at one time, and a person types them in one go.
const approvalHandleLen = 4

// approvalHandles gives each waiting call a short code a person can type.
//
// WHY NOT THE REQUEST ID. The id is 65 characters of hex. A person does not read it, type it or
// carry it to another message, and printing it in a chat bubble is what this work removes.
//
// WHY NOT "the first one" OR A NUMBER. A row can time out between the list and the answer. The
// numbers then shift and the answer decides a call the reader never saw, which is the one harm
// the id exists to prevent. A code is derived from the id, so it moves with its own row.
//
// The code is derived, not stored: there is no column for it, and a second source of truth for
// the name of a request would be a second thing to keep right. It grows until every listed call
// has its own code, so the codes are unique within the list the reader is looking at.
func approvalHandles(rows []db.ApprovalRow) map[string]string {
	for width := approvalHandleLen; ; width += 2 {
		out := make(map[string]string, len(rows))
		count := make(map[string]int, len(rows))
		for _, r := range rows {
			handle := approvalHandle(r.ID, width)
			out[r.ID] = handle
			count[handle]++
		}
		unique := true
		for _, n := range count {
			if n > 1 {
				unique = false
			}
		}
		if unique || width >= 32 {
			return out
		}
	}
}

// approvalHandle takes the code from the call half of the id. An id is "<session>:<call>", so the
// first characters of the whole id are shared by every call in one session and would collide.
func approvalHandle(id string, width int) string {
	core := strings.ToLower(strings.TrimSpace(id))
	if i := strings.LastIndex(core, ":"); i >= 0 {
		core = core[i+1:]
	}
	if len(core) > width {
		core = core[:width]
	}
	return core
}

// pendingWithHandle keeps the one row the answer named, by code or by whole request id.
//
// THE WHOLE ID STILL WORKS. Nothing prints it to a person any more, but an operator may hold one
// from a log or an earlier message, and the API path names rows this way.
//
// A code that matches more than one row selects nothing. Deciding the wrong call is the harm the
// gate exists to prevent, so an ambiguous handle falls through and the reader is asked again.
func pendingWithHandle(rows []db.ApprovalRow, qualifier string) []db.ApprovalRow {
	if named := pendingWithID(rows, qualifier); len(named) > 0 {
		return named
	}
	want := strings.ToLower(strings.TrimSpace(qualifier))
	if want == "" {
		return nil
	}
	handles := approvalHandles(rows)
	var named []db.ApprovalRow
	for _, r := range rows {
		if handles[r.ID] == want {
			named = append(named, r)
		}
	}
	if len(named) != 1 {
		return nil
	}
	return named
}

// ambiguousApprovalReply asks which call the answer is for, naming each one by its code.
//
// IT ASKS FOR THE CODE, NOT THE TOOL NAME. Two waiting calls can carry the same tool name, so a
// tool name does not always select one call and the reader would be asked the same question
// again. The code always selects one.
func ambiguousApprovalReply(rows []db.ApprovalRow) string {
	handles := approvalHandles(rows)
	var b strings.Builder
	b.WriteString("More than one call is waiting. Which one?\n")
	for _, r := range rows {
		fmt.Fprintf(&b, "- %s (code %s): %s\n", r.ToolName, handles[r.ID], noticeArgumentSummary(r.ToolInput))
	}
	fmt.Fprintf(&b, "Answer with the code, for example \"yes %s\".", handles[rows[0].ID])
	return b.String()
}
