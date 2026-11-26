package agent

import (
	"github.com/rs/zerolog/log"

	"kopos/internal/agent/memory"
	"kopos/internal/llm"
)

// yieldMemoryToConversationFloor makes the retrieval bands give way when the fixed preamble
// leaves less than conversationFloor(budget) for the conversation.
//
// It is the squeeze the KOP-419 frozen-tool decision names and nothing used to perform. A frozen
// persona surface is kept whole even when it costs more than its tool budget, because cutting a
// frozen schema changes the rendered tool prefix and clears the KV cache. Something else must
// then give way, or the conversation gets no room at all. Recorded consequence (loyd turn
// 7b02a385, 2026-11-26): 12,108 prompt tokens of a 12,288 budget before the first tool result,
// so boundNewestEvidence stubbed every newest result, the model recalled each stub, and the turn
// ended on the churn guard without reading the inbox.
//
// The memory index yields first: every entry it lists stays reachable through recall_memory.
// Active memory yields second: it is what retrieval chose for this turn. Ambient system notes
// are left alone (checkpoint restore, diagnostics). Bands are compacted with memory.CompactText,
// which keeps headers and drops trailing entries, and a band that compacts to nothing is
// dropped rather than sent empty. Any deficit the bands cannot cover is recorded, not hidden.
func (cb *ContextBuilder) yieldMemoryToConversationFloor(st *buildState, bands []llm.Message) []llm.Message {
	deficit := st.sysTokCount + st.memTokCount + st.toolTokCount + st.overlayTokCount -
		(st.budget - conversationFloor(st.budget))
	if deficit <= 0 {
		return bands
	}
	facts := memoryYieldFacts{Deficit: deficit}
	for _, kind := range []string{llm.ContextKindMemoryIndex, llm.ContextKindMemory} {
		for i := range bands {
			if deficit <= 0 || bands[i].ContextKind != kind {
				continue
			}
			before := cb.estimateTokens(bands[i].Content)
			bands[i].Content = memory.CompactText(bands[i].Content, before-deficit)
			yielded := before - cb.estimateTokens(bands[i].Content)
			st.memTokCount -= yielded
			deficit -= yielded
			if kind == llm.ContextKindMemoryIndex {
				facts.IndexYielded += yielded
			} else {
				facts.MemoryYielded += yielded
			}
		}
	}
	kept := bands[:0]
	for _, b := range bands {
		if b.Content != "" {
			kept = append(kept, b)
		}
	}
	facts.YieldedTokens = facts.IndexYielded + facts.MemoryYielded
	facts.Residual = max(deficit, 0)
	cb.recordMemoryYield(facts)
	ev := log.Warn()
	if facts.Residual > 0 {
		ev = log.Error()
	}
	ev.Int("deficit", facts.Deficit).
		Int("index_yielded", facts.IndexYielded).
		Int("memory_yielded", facts.MemoryYielded).
		Int("residual", facts.Residual).
		Int("conversation_floor", conversationFloor(st.budget)).
		Msg("context: memory bands yielded to keep the conversation floor")
	return kept
}

// memoryYieldFacts is what yieldMemoryToConversationFloor did on the most recent build. It is
// parked on the builder for the same reason as toolEvictionFacts: the build path has no
// context.Context, so the turn diagnostics read it back and record it.
type memoryYieldFacts struct {
	// Deficit is how far the preamble reached into the conversation floor before the yield.
	Deficit int
	// IndexYielded and MemoryYielded are the tokens each band gave up; YieldedTokens is their sum.
	IndexYielded  int
	MemoryYielded int
	YieldedTokens int
	// Residual is the deficit the bands could not cover. Non-zero means the conversation still
	// starts below its floor and the newest tool result can still be stubbed.
	Residual int
}

func (cb *ContextBuilder) recordMemoryYield(f memoryYieldFacts) {
	cb.toolEvictionMu.Lock()
	defer cb.toolEvictionMu.Unlock()
	cb.memoryYield = &f
}

// consumeMemoryYield takes the parked yield facts, clearing them, so one build is recorded once.
func (cb *ContextBuilder) consumeMemoryYield() (memoryYieldFacts, bool) {
	if cb == nil {
		return memoryYieldFacts{}, false
	}
	cb.toolEvictionMu.Lock()
	defer cb.toolEvictionMu.Unlock()
	f := cb.memoryYield
	cb.memoryYield = nil
	if f == nil {
		return memoryYieldFacts{}, false
	}
	return *f, true
}
