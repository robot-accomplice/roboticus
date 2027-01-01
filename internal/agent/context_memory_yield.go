package agent

import (
	"slices"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agent/memory"
	"roboticus/internal/llm"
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
//
// The cut is made once per turn (KOP-398). The builder lives for one turn, and every model call
// in the turn must extend the previous prompt, not rewrite it: on a partial prefix match the
// local llama.cpp server re-reads the whole prompt (40-72 s per call on loyd). The deficit grows
// inside a turn (request_tools hydrates schemas, the overlay grows), and recomputing the cut then
// changed the memory band between calls. So when the band inputs equal the ones the first cut was
// made from, that cut is reused verbatim and the conversation history absorbs the extra deficit.
// New band inputs get a new cut.
func (cb *ContextBuilder) yieldMemoryToConversationFloor(st *buildState, bands []llm.Message) []llm.Message {
	deficit := st.sysTokCount + st.memTokCount + st.toolTokCount + st.overlayTokCount -
		(st.budget - conversationFloor(st.budget))
	if prev := cb.frozenYieldFor(bands); prev != nil {
		return cb.reuseFrozenYield(st, prev, deficit)
	}
	in := slices.Clone(bands)
	if deficit <= 0 {
		cb.freezeYield(&frozenYield{in: in, out: slices.Clone(bands)})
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
	cb.freezeYield(&frozenYield{in: in, out: slices.Clone(kept), indexYielded: facts.IndexYielded, memoryYielded: facts.MemoryYielded})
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
	// Frozen is true when this build reused the cut an earlier build of the same turn made from
	// the same band inputs (KOP-398). Then Deficit is this build's deficit, the yielded counts
	// are the reused cut, and Residual is what the conversation history absorbs instead.
	Frozen bool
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

// frozenYield is the memory cut the first build of a turn made, keyed by the band inputs it was
// made from (KOP-398).
type frozenYield struct {
	in, out                     []llm.Message
	indexYielded, memoryYielded int
}

// frozenYieldFor returns the frozen cut when bands equal the inputs it was made from, else nil.
func (cb *ContextBuilder) frozenYieldFor(bands []llm.Message) *frozenYield {
	cb.toolEvictionMu.Lock()
	defer cb.toolEvictionMu.Unlock()
	f := cb.yieldFrozen
	if f == nil || !slices.EqualFunc(f.in, bands, func(a, b llm.Message) bool {
		return a.ContextKind == b.ContextKind && a.Role == b.Role && a.Content == b.Content
	}) {
		return nil
	}
	return f
}

func (cb *ContextBuilder) freezeYield(f *frozenYield) {
	cb.toolEvictionMu.Lock()
	defer cb.toolEvictionMu.Unlock()
	cb.yieldFrozen = f
}

// reuseFrozenYield returns the frozen cut byte for byte and charges it as the first build did.
// The deficit this build has beyond that cut is left to the conversation history and recorded as
// the residual, so a turn whose preamble grew is visible in the diagnostics (Rule 13).
func (cb *ContextBuilder) reuseFrozenYield(st *buildState, f *frozenYield, deficit int) []llm.Message {
	yielded := f.indexYielded + f.memoryYielded
	st.memTokCount -= yielded
	if deficit > 0 || yielded > 0 {
		cb.recordMemoryYield(memoryYieldFacts{
			Deficit:       deficit,
			IndexYielded:  f.indexYielded,
			MemoryYielded: f.memoryYielded,
			YieldedTokens: yielded,
			Residual:      max(deficit-yielded, 0),
			Frozen:        true,
		})
	}
	return slices.Clone(f.out)
}
