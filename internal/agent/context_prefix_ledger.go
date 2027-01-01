package agent

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"sync"

	"github.com/rs/zerolog/log"

	"roboticus/internal/llm"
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
	coreHead [32]byte               // system prompt and lessons only (excludes tool catalog)
	tools    [32]byte               // tool schemas, which render ahead of every message
	toolDefs []llm.ToolDef          // exact tool schemas sent on the previous request
	toolMap       map[string][32]byte // tool name -> digest of its ToolDefinition
	retrievedMsgs map[[32]byte]struct{}
	used          uint64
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
	head, coreHead, _, _ := splitPreamble(st.result)
	toolsDigest := digestOf(cb.toolDefs)
	sameTools := head == prev.head && toolsDigest == prev.tools
	reusableSuperset := coreHead == prev.coreHead && len(cb.toolDefs) > 0 && surfaceWidenAllowed(session) &&
		(toolsSubsetOf(cb.toolDefs, prev.toolMap) || canReusePriorToolsOnLightFollowUp(session, prev, history))
	if !sameTools && !reusableSuperset {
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
	head, coreHead, retrieved, firstSession := splitPreamble(fresh.Messages)
	tools := digestOf(fresh.Tools)

	promptLedgerMu.Lock()
	prev := promptLedger[session.ID]
	promptLedgerMu.Unlock()

	kept, keptTools, reason := cb.extendPrevious(session, prev, history, st, fresh, head, coreHead, tools, retrieved, firstSession)
	out := fresh
	if kept != nil {
		out = &llm.Request{}
		*out = *fresh
		out.Messages = kept.messages
		if keptTools != nil {
			out.Tools = keptTools
		}
	} else {
		_, initialSeen := diffRetrievedMessages(retrieved, nil)
		kept = ledgerEntryFor(fresh.Messages, history, head, coreHead, tools, fresh.Tools, initialSeen)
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
func (cb *ContextBuilder) extendPrevious(session *Session, prev *promptLedgerEntry, history []llm.Message, st *buildState, fresh *llm.Request, head, coreHead, tools [32]byte, retrieved []llm.Message, firstSession int) (*promptLedgerEntry, []llm.ToolDef, string) {
	if prev == nil {
		return nil, nil, "no previous request"
	}
	if st.digestConsumed {
		return nil, nil, "a compaction digest replaced the history"
	}
	effectiveHead := head
	effectiveToolsDigest := tools
	effectiveToolDefs := fresh.Tools
	var reusedTools []llm.ToolDef

	if prev.head != head || prev.tools != tools {
		// When a follow-up turn selects a subset of the previous turn's tools (causing both
		// fresh.Tools and toolCatalog to shift while system prompt + lessons stay identical),
		// keep the previous turn's tool superset and catalog so the local KV cache stays warm.
		// Never widen a tools-off request or a frozen/non-widenable surface.
		if coreHead == prev.coreHead && len(fresh.Tools) > 0 && surfaceWidenAllowed(session) &&
			(toolsSubsetOf(fresh.Tools, prev.toolMap) || canReusePriorToolsOnLightFollowUp(session, prev, history)) {
			effectiveHead = prev.head
			effectiveToolsDigest = prev.tools
			effectiveToolDefs = slices.Clone(prev.toolDefs)
			reusedTools = effectiveToolDefs
		} else if prev.head != head {
			return nil, nil, "the system prompt or tool catalog changed"
		} else {
			return nil, nil, "the tool set changed"
		}
	}
	covered, reason := coveredHistory(prev.history, history)
	if reason != "" {
		return nil, nil, reason
	}
	lastOld := -1
	for i, m := range fresh.Messages {
		if m.SessionSeq > 0 && m.SessionSeq <= covered {
			lastOld = i
		}
	}
	if lastOld < 0 || firstSession < 0 {
		return nil, nil, "the fresh build holds none of the previous session messages"
	}
	bodyEnd := lastSessionIndex(prev.messages) + 1
	delta := slices.Clone(fresh.Messages[lastOld+1:])
	addedRetrieved, nextRetrieved := diffRetrievedMessages(retrieved, prev.retrievedMsgs)
	if len(addedRetrieved) > 0 {
		delta = insertAtTurnStart(delta, addedRetrieved, covered)
	}
	messages := append(slices.Clone(prev.messages[:bodyEnd]), delta...)

	if st.budget > 0 && cb.estimateRequestTokens(messages, effectiveToolDefs)+cb.measuredOverhead() > st.budget {
		return nil, nil, "keeping the previous request would exceed the budget"
	}
	entry := ledgerEntryFor(messages, history, effectiveHead, coreHead, effectiveToolsDigest, effectiveToolDefs, nextRetrieved)
	return entry, reusedTools, ""
}

// diffRetrievedMessages returns only the retrieved messages whose exact wire digest has not
// already been sent in prevSeen, along with the updated digest set. Deduplicating per message
// prevents an unchanged Active Memory or Memory Index band from being re-injected on every turn
// whenever a single sibling band (such as an ambient note or semantic recall) changes.
func diffRetrievedMessages(retrieved []llm.Message, prevSeen map[[32]byte]struct{}) ([]llm.Message, map[[32]byte]struct{}) {
	nextSeen := make(map[[32]byte]struct{}, len(prevSeen)+len(retrieved))
	for d := range prevSeen {
		nextSeen[d] = struct{}{}
	}
	var added []llm.Message
	for _, m := range retrieved {
		d := digestOf(m)
		if _, ok := nextSeen[d]; ok {
			continue
		}
		nextSeen[d] = struct{}{}
		added = append(added, m)
	}
	return added, nextSeen
}

func ledgerEntryFor(messages, history []llm.Message, head, coreHead, tools [32]byte, toolDefs []llm.ToolDef, retrievedMsgs map[[32]byte]struct{}) *promptLedgerEntry {
	clonedDefs := slices.Clone(toolDefs)
	toolMap := make(map[string][32]byte, len(clonedDefs))
	for _, td := range clonedDefs {
		toolMap[td.Function.Name] = digestOf(td)
	}
	entry := &promptLedgerEntry{
		messages:      messages,
		head:          head,
		coreHead:      coreHead,
		tools:         tools,
		toolDefs:      clonedDefs,
		toolMap:       toolMap,
		retrievedMsgs: retrievedMsgs,
	}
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

func toolsSubsetOf(sub []llm.ToolDef, sup map[string][32]byte) bool {
	if len(sub) > len(sup) {
		return false
	}
	for _, td := range sub {
		want, ok := sup[td.Function.Name]
		if !ok || want != digestOf(td) {
			return false
		}
	}
	return true
}

// canReusePriorToolsOnLightFollowUp keeps Turn 1's tool surface on light or
// conversational follow-ups — and on initial slow-local listen follow-ups when
// request_tools is already present — so speculative tool expansion does not
// invalidate the local KV cache (request_tools remains resident-native for
// on-demand mid-turn hydration).
func canReusePriorToolsOnLightFollowUp(session *Session, prev *promptLedgerEntry, history []llm.Message) bool {
	if session == nil || prev == nil || len(prev.toolDefs) == 0 {
		return false
	}
	weight := session.TurnWeight()
	intent := session.TaskIntent()
	if weight == "light" || intent == "conversational" {
		return true
	}
	// On slow local voice/listen turns, speculative tool widening (e.g. 7 -> 10 tools)
	// wipes the 8-10k token KV cache (+25-30s) before the model even asks for a tool.
	// Only apply at turn start (last history message is user); once a mid-turn tool
	// runs (such as request_tools), allow the hydrated surface to take effect.
	if session.SlowLocalRoute() && session.Channel == "listen" && len(history) > 0 && history[len(history)-1].Role == "user" {
		_, hasHydrate := prev.toolMap["request_tools"]
		return hasHydrate
	}
	return false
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

// splitPreamble returns the digest of the fixed head (system prompt, tool catalog and lessons),
// the digest of the core head (system prompt and lessons, excluding tool catalog), the retrieved
// context in front of the history, and the index of the first session message.
func splitPreamble(msgs []llm.Message) (head, coreHead [32]byte, retrieved []llm.Message, firstSession int) {
	firstSession = -1
	var fixed []llm.Message
	var coreFixed []llm.Message
	for i, m := range msgs {
		if m.SessionSeq > 0 {
			firstSession = i
			break
		}
		switch m.ContextKind {
		case llm.ContextKindSystem, llm.ContextKindLessons:
			fixed = append(fixed, m)
			coreFixed = append(coreFixed, m)
		case llm.ContextKindToolCatalog:
			fixed = append(fixed, m)
		case llm.ContextKindDynamicGrounding, llm.ContextKindReflection, llm.ContextKindExecutionOverlay:
			// Placed by position rules of their own; the fresh build puts them after the history.
		default:
			retrieved = append(retrieved, m)
		}
	}
	return digestOf(fixed), digestOf(coreFixed), retrieved, firstSession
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
