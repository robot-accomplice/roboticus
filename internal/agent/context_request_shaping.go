// Code organization: part of package agent, split from context_request_assembly.go (~500-line cap).
package agent

import (
	"fmt"

	"roboticus/internal/llm"
)

// defaultCompressionTargetRatio is the ratio used when an operator turns
// PromptCompression on without tuning it. Unset must not fall through to
// SmartCompress's 0.1 clamp: that discards nine tenths of the prompt for someone who
// only asked for compression to be enabled, which reads as the framework losing
// context rather than obeying a setting.
const defaultCompressionTargetRatio = 0.6

// responseSpaceTightThreshold: below this many tokens of response headroom the shaping hint
// fires to keep the answer brief. Above it there is ample room, and advertising a large budget
// would invite verbosity -- the opposite of the intent -- so no hint is emitted. A small
// multiple of the floor; soak-tuned.
const responseSpaceTightThreshold = 4 * minCompletionBudget

// responseSpaceShaping returns a soft, size-aware system directive that keeps the answer
// complete-but-brief when response headroom is genuinely tight. Length is controlled by this
// generation-time shaping, not a hard max_tokens guillotine (which severed in-flight output).
// Returns ok=false when the window is unknown (no reliable budget) or headroom is ample.
func (cb *ContextBuilder) responseSpaceShaping(messages []llm.Message) (llm.Message, bool) {
	headroom := cb.completionBudget(messages)
	if headroom <= 0 || headroom > responseSpaceTightThreshold {
		return llm.Message{}, false
	}
	content := fmt.Sprintf("[Response space is limited this turn (about %d tokens remain). Give a complete, "+
		"self-contained answer, but be brief and skip preamble.]", headroom)
	return llm.Message{Role: "system", Content: content, ContextKind: llm.ContextKindExecutionOverlay}, true
}
