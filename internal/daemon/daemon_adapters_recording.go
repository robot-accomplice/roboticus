// Code organization: part of package daemon, split from daemon_adapters_execution.go (~500-line cap).
//
// These are the post-turn write-back adapters: they persist or decorate a turn's durable record after
// the turn has run. toolCallRecorderAdapter writes the tool_calls ledger; nicknameAdapter writes the
// session title. Both run off the guarded inference path, on a turn that has already produced its work.
package daemon

import (
	"context"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agent"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/session"
	"roboticus/internal/textutil"
)

// toolLedgerPersistTimeout bounds the detached ledger write. It mirrors the pipeline's
// persistenceFlushTimeout: long enough to survive a contended state.db, short enough that a stuck
// write cannot pin a connection indefinitely after the turn is already gone.
const toolLedgerPersistTimeout = 5 * time.Second

type toolCallRecorderAdapter struct {
	store *db.Store
}

func (a *toolCallRecorderAdapter) RecordToolExecution(ctx context.Context, rec agent.ToolExecutionRecord) error {
	if a == nil || a.store == nil || rec.TurnID == "" {
		return nil
	}
	// Detach the ledger WRITE from the turn's cancellable context. On a barge-in TurnCanceller
	// cancels the turn's context tree, and database/sql checks ctx.Err() before it acquires a conn:
	// a cancelled ctx skips the INSERT entirely. A tool that had JUST committed a side effect would
	// then leave no tool_calls row, and finalizeTurn's interruption record reads an empty ledger and
	// under-claims a committed, un-doable action as a clean turn. The read side already detaches; the
	// write must too. Only this record-write context detaches (bounded timeout, minimal lock hold);
	// the tool EXECUTION stays cancellable, so a barge-in still stops the tool.
	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), toolLedgerPersistTimeout)
	defer cancel()
	repo := db.NewToolsRepository(a.store)
	return repo.Record(persistCtx, db.ToolCallRow{
		ID:         rec.TurnID + ":" + rec.ToolCallID,
		TurnID:     rec.TurnID,
		ToolName:   rec.ToolName,
		Input:      rec.Input,
		Output:     rec.Output,
		Status:     rec.Status,
		DurationMs: rec.DurationMs,
	})
}

// nicknameAdapter wraps *llm.Service + *db.Store → pipeline.NicknameRefiner.
//
// APPROVED OFF-PIPELINE LLM CALLER: although this adapter is registered as a
// pipeline refiner, its Refine call reaches llm.Complete DIRECTLY, bypassing
// the guarded inference path — hence the exemption. Nickname refinement is a
// cosmetic post-turn decoration (a short session title from the first user
// message): not agent inference, no behavioral effect, no policy or guard-chain
// requirements, and the direct call avoids guard overhead for a trivial
// 20-token generation. See the off-pipeline LLM caller registry in ARCHITECTURE.md.
type nicknameAdapter struct {
	llm   *llm.Service
	store *db.Store
}

func (a *nicknameAdapter) Refine(ctx context.Context, session *session.Session) {
	// Find first user message to use as basis for title generation.
	var firstUserMsg string
	for _, m := range session.Messages() {
		if m.Role == "user" {
			firstUserMsg = m.Content
			break
		}
	}
	if firstUserMsg == "" {
		return
	}

	// Truncate long messages for the prompt.
	snippet := firstUserMsg
	if len(snippet) > 200 {
		snippet = textutil.TruncateBytes(snippet, 200)
	}

	req := &llm.Request{
		Messages: []llm.Message{
			{Role: "system", Content: "Generate a concise 2-4 word title for a conversation that starts with the following message. Respond with ONLY the title, no quotes or punctuation."},
			{Role: "user", Content: snippet},
		},
		MaxTokens:   20,
		NoReasoning: true,
		NoEscalate:  true,
	}

	callCtx := llm.WithCostSource(core.WithLLMCaller(ctx, "session_nickname"), llm.CostSourceBackground, "session_nickname")
	resp, err := a.llm.Complete(callCtx, req)
	if err != nil {
		log.Warn().Err(err).Str("session", session.ID).Msg("nickname refinement LLM call failed")
		return
	}

	title := strings.TrimSpace(resp.Content)
	if title == "" || len(title) > 60 {
		return
	}

	_, err = a.store.ExecContext(ctx,
		`UPDATE sessions SET nickname = ? WHERE id = ?`,
		title, session.ID,
	)
	if err != nil {
		log.Warn().Err(err).Str("session", session.ID).Msg("failed to update session nickname")
	}
}
