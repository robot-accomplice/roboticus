package compaction

import (
	"context"
	"strings"

	"roboticus/internal/llm"
)

// repairRole is the role used for the verbatim self-repair message appended when
// the proof finds a load-bearing token missing from the assembled digest.
const repairRole = "system"

// Engine is the intelligent compaction core. It is stateless and safe to reuse;
// the optional ChaffSummarizer is the only dependency, injected at construction.
type Engine struct {
	summarizer ChaffSummarizer // may be nil => deterministic, model-free chaff reduction
}

// NewEngine constructs an Engine. Pass nil for structured-only (model-free)
// compaction; pass a ChaffSummarizer to enable the optional cheap-model chaff
// pass. The fact-preservation guarantee holds either way.
func NewEngine(s ChaffSummarizer) *Engine {
	return &Engine{summarizer: s}
}

// Compact sifts wheat from chaff over a window of older conversation messages,
// targeting budget estimated tokens, and returns a Digest that ALWAYS satisfies
// the fact-preservation proof.
//
// Pipeline:
//  1. STRUCTURED SPINE — classify each message's spans as wheat (load-bearing,
//     preserved verbatim) or chaff (filler).
//  2. CHAFF PASS — compress chaff via the summarizer, or deterministically when
//     nil. The model only ever sees chaff.
//  3. PROOF + SELF-REPAIR — collect all source load-bearing tokens, assert each
//     is in the digest, and re-append the missing source span(s) verbatim until
//     the proof holds. The returned Digest's Proof.AllPreserved is always true.
//
// budget is advisory for chaff compression aggressiveness; the load-bearing
// guarantee is never traded for the budget (a digest may exceed budget if wheat
// alone does, exactly as the single-source SmartCompress hard-keep contract).
func (e *Engine) Compact(ctx context.Context, window []llm.Message, budget int, opts ...CompactOptions) (Digest, error) {
	var opt CompactOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	source := append([]llm.Message(nil), window...)
	loadBearing := loadBearingTokens(source)

	digestMsgs := e.assemble(ctx, source, budget, opt)
	if opt.DeduplicateAssistantEchoes == nil || *opt.DeduplicateAssistantEchoes {
		digestMsgs = deduplicateAssistantEchoes(digestMsgs)
	}
	if hdr, ok := e.buildStructuredSummaryMessage(ctx, opt.Structured, opt.MaxPreviousDigestRunes); ok {
		digestMsgs = append([]llm.Message{hdr}, digestMsgs...)
	}

	preserved, missing := prove(loadBearing, digestMsgs)
	var repairs []string
	if len(missing) > 0 {
		repairs = repairSpans(missing, source)
		if len(repairs) > 0 {
			digestMsgs = append(digestMsgs, llm.Message{
				Role:    repairRole,
				Content: "[preserved facts] " + strings.Join(repairs, " "),
			})
		}
		// Re-prove against the repaired digest.
		preserved, missing = prove(loadBearing, digestMsgs)
	}

	modelName := strings.TrimSpace(opt.ModelName)
	if modelName == "" {
		modelName = "none"
	}

	return Digest{
		Messages:     digestMsgs,
		SourceTokens: estimateTokens(source),
		DigestTokens: estimateTokens(digestMsgs),
		Model:        modelName,
		Proof: Proof{
			LoadBearing:  loadBearing,
			Preserved:    preserved,
			Missing:      missing,
			AllPreserved: len(missing) == 0,
			Repairs:      repairs,
		},
	}, nil
}

// assemble runs the spine + chaff pass over the window, producing the compact
// per-message representation BEFORE the proof. Messages with tool calls or
// no textual content are kept as-is (their structure / observed evidence is not
// elastic prose); textual messages have wheat preserved verbatim and chaff
// compressed.
func (e *Engine) assemble(ctx context.Context, window []llm.Message, budget int, opt CompactOptions) []llm.Message {
	userVerbatimMax := opt.UserVerbatimMaxRunes
	if userVerbatimMax == 0 {
		userVerbatimMax = defaultUserVerbatimMaxRunes
	}
	out := make([]llm.Message, 0, len(window))
	for _, m := range window {
		if len(m.ToolCalls) > 0 || strings.TrimSpace(m.Content) == "" {
			out = append(out, m)
			continue
		}
		// Short/normal user turns stay 100% verbatim so asks, names, and constraints
		// are never truncated (long_mixed_topic_continuity). Long older user turns
		// (> userVerbatimMax runes) keep the opening sentence plus every sentence
		// carrying a load-bearing fact, backticked identifier, proper noun, or
		// constraint/directive keyword, dropping pure framing prose.
		if m.Role == "user" {
			if userVerbatimMax < 0 || len([]rune(m.Content)) <= userVerbatimMax {
				out = append(out, m)
				continue
			}
			nm := m
			nm.Content = compactLongUserContent(m.Content)
			out = append(out, nm)
			continue
		}
		compact := e.compactContent(ctx, m.Content, budget)
		if strings.TrimSpace(compact) == "" {
			// Whole message was chaff and dropped; omit it. Any load-bearing
			// token (there is none here, by construction) would be recovered by
			// the proof regardless.
			continue
		}
		nm := m
		nm.Content = compact
		out = append(out, nm)
	}
	return out
}

// compactContent applies the spine to one message body: wheat spans verbatim,
// chaff spans reduced (via summarizer or deterministically). Spans are rejoined
// in original order so the digest reads naturally.
func (e *Engine) compactContent(ctx context.Context, content string, budget int) string {
	spans := classifyMessage(content)
	parts := make([]string, 0, len(spans))
	// chaffAggression: at a tighter budget, drop chaff entirely rather than
	// keeping a lead. budget<=0 means "no chaff prose".
	dropAllChaff := budget <= 0
	for _, sp := range spans {
		if sp.wheat {
			parts = append(parts, sp.text)
			continue
		}
		if dropAllChaff {
			continue
		}
		if r := reduceChaff(ctx, e.summarizer, sp.text); r != "" {
			parts = append(parts, r)
		}
	}
	return strings.Join(parts, " ")
}

// estimateTokens sums estimated tokens across messages, with per-message framing
// overhead, mirroring the pipeline's estimator so reduction numbers are
// comparable across compaction sites.
func estimateTokens(msgs []llm.Message) int {
	total := 0
	for _, m := range msgs {
		total += 4 // role + framing overhead
		total += llm.EstimateTokens(m.Content)
	}
	return total
}
