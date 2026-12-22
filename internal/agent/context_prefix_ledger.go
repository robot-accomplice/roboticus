package agent

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"sync"

	"github.com/rs/zerolog/log"

	"kopos/internal/llm"
)

// The prompt ledger makes each request of a session extend the previous one.
//
// WHY. A local inference server reuses its saved prompt only up to the first changed byte. The
// builder derives every request from scratch, and this turn's retrieved memory, notes and topic
// summaries sit ahead of the history, so the first call of each new turn changed the prompt right
// after the system prompt (recorded 2026-12-08: 12.7k-16.8k tokens re-read, 49-69 s per turn). On a
// hybrid or sliding-window model a change anywhere before the server's last checkpoint costs the
// whole prompt, so this holds for every model only if what was sent stays as it was sent.
//
// HOW. The ledger keeps the last request sent for each session. The next request is that request up
// to its last session message (its trailing notes are dropped, they change by design), then
// everything the fresh build placed after the session messages the ledger already holds. When the
// fresh build's retrieved context (memory, memory index, ambient notes, topic summaries) differs
// from what the model last received, the new context goes in front of the new user message, where
// the turn starts. The fresh build is used instead, and becomes the new base, whenever keeping is
// unsafe: the fixed head or the tool set changed, the history the ledger holds was edited, a
// sitting boundary moved messages into an earlier sitting, a compaction digest was consumed, or the
// kept request would exceed the budget. Each decision is logged with its reason.

// maxPromptLedgerSessions bounds the ledger: one entry per session, the least recently used goes.
const maxPromptLedgerSessions = 64

type promptLedgerEntry struct {
	messages []llm.Message          // the request as last built for the session
	history  []ledgerHistoryMessage // the session history the request was built from
	head     [32]byte               // the fixed head: system prompt, tool catalog and lessons
	tools    [32]byte               // tool schemas, which render ahead of every message
	context  [32]byte               // retrieved context the model last received
	used     uint64
}

// ledgerHistoryMessage is one session message as the ledger compares it.
type ledgerHistoryMessage struct {
	digest  [32]byte // wire form
	role    string   // with head, names the message when the history no longer matches
	head    string
	stored  bool // the session store keeps it across turns (not a tool step or a turn-only note)
	earlier bool // it belonged to an earlier sitting
}

var (
	promptLedgerMu    sync.Mutex
	promptLedger      = map[string]*promptLedgerEntry{}
	promptLedgerClock uint64
)

// stampSessionSeq returns a copy of messages with each one's 1-based position set, so the ledger
// can tell session messages from the ones the builder adds.
func stampSessionSeq(messages []llm.Message) []llm.Message {
	out := slices.Clone(messages)
	for i := range out {
		out[i].SessionSeq = i + 1
	}
	return out
}

// buildRequestFromMessages builds the request for session from messages.
//
// The compaction digest and the ledger both bound what a request re-sends, and they conflict: the
// producer writes a new digest after every turn, and a consumed digest replaces the older history,
// so the request is rebuilt and the server reads all of it again. RECORDED 2026-12-17 (F8 replay of
// a live store copy, 194 turns, a retrieval band that changes each turn): prefix reuse was 51%
// without the digest and 1% with it. So while the ledger can extend the previous request, the digest
// waits: the server already holds the older messages. When the request must be built fresh anyway
// (budget, a changed head, an edited history), the build is repeated with the digest, and that
// smaller request starts the next run of kept requests.
func (cb *ContextBuilder) buildRequestFromMessages(session *Session, messages []llm.Message, trailingSystemOverlay []string) *llm.Request {
	req, deferred, kept := cb.buildRequestOnce(session, messages, trailingSystemOverlay, false)
	if deferred && !kept {
		req, _, _ = cb.buildRequestOnce(session, messages, trailingSystemOverlay, true)
	}
	return req
}

// ledgerCanExtend reports whether the ledger holds a previous request for session that this build
// can extend, judged before the history is assembled: the same fixed head and tool set, and a
// history that still holds the previous one. The budget is checked later, in extendPrevious.
func (cb *ContextBuilder) ledgerCanExtend(session *Session, history []llm.Message, st *buildState) bool {
	if session == nil || session.ID == "" {
		return false
	}
	promptLedgerMu.Lock()
	prev := promptLedger[session.ID]
	promptLedgerMu.Unlock()
	if prev == nil {
		return false
	}
	head, _, _ := splitPreamble(st.result)
	if head != prev.head || digestOf(cb.toolDefs) != prev.tools {
		return false
	}
	_, reason := coveredHistory(prev.history, history)
	return reason == ""
}

// applyPromptLedger returns the request to send, fresh or the previous request extended, and
// whether it is the previous request extended. digestDeferred is recorded with the decision.
func (cb *ContextBuilder) applyPromptLedger(session *Session, history []llm.Message, st *buildState, fresh *llm.Request, digestDeferred bool) (*llm.Request, bool) {
	if session == nil || session.ID == "" || fresh == nil {
		return fresh, false
	}
	head, retrieved, firstSession := splitPreamble(fresh.Messages)
	tools := digestOf(fresh.Tools)

	promptLedgerMu.Lock()
	prev := promptLedger[session.ID]
	promptLedgerMu.Unlock()

	kept, reason := cb.extendPrevious(prev, history, st, fresh, head, tools, retrieved, firstSession)
	out := fresh
	if kept != nil {
		out = &llm.Request{}
		*out = *fresh
		out.Messages = kept.messages
	} else {
		kept = ledgerEntryFor(fresh.Messages, history, head, tools, digestOf(retrieved))
	}
	promptLedgerMu.Lock()
	promptLedgerClock++
	kept.used = promptLedgerClock
	promptLedger[session.ID] = kept
	evictPromptLedger()
	promptLedgerMu.Unlock()

	ev := log.Debug()
	if prev != nil {
		ev = log.Info()
	}
	ev.Str("session", session.ID).Bool("kept_previous", reason == "").Str("rebuild_reason", reason).
		Bool("digest_deferred", digestDeferred).
		Int("messages", len(out.Messages)).Int("session_messages", len(kept.history)).
		Msg("prompt ledger: request extends the previous one, or was rebuilt for the reason given")
	return out, reason == ""
}

// extendPrevious builds the extended request, or returns the reason it cannot.
func (cb *ContextBuilder) extendPrevious(prev *promptLedgerEntry, history []llm.Message, st *buildState, fresh *llm.Request, head, tools [32]byte, retrieved []llm.Message, firstSession int) (*promptLedgerEntry, string) {
	switch {
	case prev == nil:
		return nil, "no previous request"
	case st.digestConsumed:
		return nil, "a compaction digest replaced the history"
	case prev.head != head:
		return nil, "the system prompt or tool catalog changed"
	case prev.tools != tools:
		return nil, "the tool set changed"
	}
	covered, reason := coveredHistory(prev.history, history)
	if reason != "" {
		return nil, reason
	}
	lastOld := -1
	for i, m := range fresh.Messages {
		if m.SessionSeq > 0 && m.SessionSeq <= covered {
			lastOld = i
		}
	}
	if lastOld < 0 || firstSession < 0 {
		return nil, "the fresh build holds none of the previous session messages"
	}
	bodyEnd := lastSessionIndex(prev.messages) + 1
	delta := slices.Clone(fresh.Messages[lastOld+1:])
	retrievedDigest := digestOf(retrieved)
	if retrievedDigest != prev.context && len(retrieved) > 0 {
		delta = insertAtTurnStart(delta, retrieved, covered)
	}
	messages := append(slices.Clone(prev.messages[:bodyEnd]), delta...)

	if st.budget > 0 && cb.estimateRequestTokens(messages, fresh.Tools)+cb.measuredOverhead() > st.budget {
		return nil, "keeping the previous request would exceed the budget"
	}
	entry := ledgerEntryFor(messages, history, head, tools, retrievedDigest)
	return entry, ""
}

func ledgerEntryFor(messages, history []llm.Message, head, tools, context [32]byte) *promptLedgerEntry {
	entry := &promptLedgerEntry{messages: messages, head: head, tools: tools, context: context}
	for _, m := range history {
		entry.history = append(entry.history, ledgerHistoryMessage{
			digest:  digestOf(m),
			role:    m.Role,
			head:    messageHead(m.Content),
			stored:  m.Role != "tool" && len(m.ToolCalls) == 0 && !m.TurnOnly,
			earlier: m.EarlierSitting,
		})
	}
	return entry
}

// coveredHistory returns how many leading messages of the current history the previous request
// already holds, or the reason it holds none safely. Inside a turn the history only grows. Across a
// turn the session store drops the finished turn's tool calls and tool results, so the history
// holds the previous one minus those; the request keeps them as they were sent.
func coveredHistory(prev []ledgerHistoryMessage, history []llm.Message) (int, string) {
	// mismatch names the first held message the history no longer has, or "" when all are there.
	mismatch := func(kept []ledgerHistoryMessage) string {
		for i, p := range kept {
			if i >= len(history) {
				return fmt.Sprintf("message %d (%s) is missing: held %q", i, p.role, p.head)
			}
			if digestOf(history[i]) != p.digest {
				return fmt.Sprintf("message %d differs: held %s %q, now %s %q", i, p.role, p.head, history[i].Role, messageHead(history[i].Content))
			}
		}
		return ""
	}
	var stored []ledgerHistoryMessage
	for _, p := range prev {
		if p.stored {
			stored = append(stored, p)
		}
	}
	kept, ok := prev, mismatch(prev) == ""
	if !ok && mismatch(stored) == "" {
		kept, ok = stored, true
	}
	// The session reload holds the last stored messages only, so a turn's history can start later
	// than the previous one: the oldest held messages aged out of the window. The request still
	// holds them and the server still has their bytes, so they stay.
	//
	// A slide keeps the window full, so the history is never shorter than the stored messages the
	// request held. A shorter history is a cleared or new conversation, which can begin with the
	// same words as the end of the old one ("Hi"): that is not a slide.
	for _, candidate := range [][]ledgerHistoryMessage{prev, stored} {
		for slid := 1; !ok && len(history) >= len(stored) && slid < len(candidate); slid++ {
			if mismatch(candidate[slid:]) == "" {
				kept, ok = candidate[slid:], true
			}
		}
	}
	if !ok {
		return 0, "the history the previous request holds was edited: " + mismatch(stored)
	}
	for i, p := range kept {
		if history[i].EarlierSitting != p.earlier {
			return 0, "a sitting boundary moved messages into an earlier sitting"
		}
	}
	return len(kept), ""
}

// splitPreamble returns the digest of the fixed head (system prompt, tool catalog and lessons), the
// retrieved context in front of the history, and the index of the first session message.
func splitPreamble(msgs []llm.Message) (head [32]byte, retrieved []llm.Message, firstSession int) {
	firstSession = -1
	var fixed []llm.Message
	for i, m := range msgs {
		if m.SessionSeq > 0 {
			firstSession = i
			break
		}
		switch m.ContextKind {
		case llm.ContextKindSystem, llm.ContextKindToolCatalog, llm.ContextKindLessons:
			fixed = append(fixed, m)
		case llm.ContextKindDynamicGrounding, llm.ContextKindReflection, llm.ContextKindExecutionOverlay:
			// Placed by position rules of their own; the fresh build puts them after the history.
		default:
			retrieved = append(retrieved, m)
		}
	}
	return digestOf(fixed), retrieved, firstSession
}

// insertAtTurnStart puts the retrieved context in front of the new user message (and in front of
// the grounding that precedes it), or at the start of the delta when the delta holds no new user
// message.
func insertAtTurnStart(delta, retrieved []llm.Message, covered int) []llm.Message {
	at := 0
	for i, m := range delta {
		if m.Role == "user" && m.SessionSeq > covered {
			at = i
			for at > 0 && delta[at-1].ContextKind == llm.ContextKindDynamicGrounding {
				at--
			}
			break
		}
	}
	return slices.Insert(delta, at, retrieved...)
}

func lastSessionIndex(msgs []llm.Message) int {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].SessionSeq > 0 {
			return i
		}
	}
	return -1
}

// digestOf hashes the wire form: the JSON tags keep only what the provider receives.
func digestOf(v any) [32]byte {
	b, _ := json.Marshal(v)
	return sha256.Sum256(b)
}

func invalidatePromptLedger(sessionID string) {
	if sessionID == "" {
		return
	}
	promptLedgerMu.Lock()
	delete(promptLedger, sessionID)
	promptLedgerMu.Unlock()
}

func evictPromptLedger() {
	for len(promptLedger) > maxPromptLedgerSessions {
		oldest, at := "", ^uint64(0)
		for id, e := range promptLedger {
			if e.used < at {
				oldest, at = id, e.used
			}
		}
		delete(promptLedger, oldest)
	}
}
