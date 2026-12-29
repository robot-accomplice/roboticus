package llm

import (
	"crypto/sha256"
	"fmt"
)

type ToolMessageNormalizationDisposition string

const (
	ToolMessageNoTransformNeeded      ToolMessageNormalizationDisposition = "no_transform_needed"
	ToolMessageQualifiedTransform     ToolMessageNormalizationDisposition = "qualified_transform_applied"
	ToolMessageTransformFailed        ToolMessageNormalizationDisposition = "transform_failed"
	ToolMessageNoQualifiedTransformer ToolMessageNormalizationDisposition = "no_qualified_transformer"
)

type ToolMessageNormalizationFidelity string

const (
	ToolMessageExact    ToolMessageNormalizationFidelity = "exact"
	ToolMessageRepaired ToolMessageNormalizationFidelity = "repaired"
	// ToolMessageMediaDropped marks a normalization that flattened a message to
	// text on a text-only provider path AND had to discard perceivable image
	// media (a captured camera frame or an inline image) the model cannot receive
	// on that connection. It is a stronger downgrade than ToolMessageRepaired:
	// repaired text still carries the same information, whereas dropped media is a
	// capability the model was told it had and does not on this provider, so the
	// boundary records it distinctly for RCA and the transcript tells the model
	// outright rather than letting it describe a picture it never received.
	ToolMessageMediaDropped ToolMessageNormalizationFidelity = "media_dropped"
)

type ProviderMessageNormalizationInput struct {
	Format                       APIFormat
	Behavior                     ProviderBehavior
	IsLocal                      bool
	Messages                     []Message
	DisableStructuredToolHistory bool
}

type ProviderMessageNormalizationResult struct {
	Messages    []map[string]any
	Transformer string
	Disposition ToolMessageNormalizationDisposition
	Fidelity    ToolMessageNormalizationFidelity
	Reason      string
}

type ProviderMessageNormalizer interface {
	Name() string
	Qualifies(input ProviderMessageNormalizationInput) bool
	Normalize(input ProviderMessageNormalizationInput) ([]map[string]any, ToolMessageNormalizationFidelity, error)
}

type ToolMessageNormalizationFactory struct {
	normalizers []ProviderMessageNormalizer
}

func NewToolMessageNormalizationFactory() *ToolMessageNormalizationFactory {
	return &ToolMessageNormalizationFactory{
		normalizers: []ProviderMessageNormalizer{
			ollamaMessageNormalizer{},
			openAICompatibleMessageNormalizer{},
			textTranscriptMessageNormalizer{},
		},
	}
}

func (f *ToolMessageNormalizationFactory) NormalizeProviderMessages(input ProviderMessageNormalizationInput) ProviderMessageNormalizationResult {
	if f == nil {
		f = NewToolMessageNormalizationFactory()
	}
	// Conform BEFORE any normalizer runs, so every provider path inherits it.
	input.Messages = conformToolCallIDs(input.Messages)
	// Repair BEFORE any normalizer runs, for the same reason: no provider accepts invalid JSON.
	var repairReason string
	input.Messages, repairReason = downgradeInvalidToolCallArgs(input.Messages)
	for _, normalizer := range f.normalizers {
		if !normalizer.Qualifies(input) {
			continue
		}
		msgs, fidelity, err := normalizer.Normalize(input)
		if err != nil {
			return ProviderMessageNormalizationResult{
				Messages:    nil,
				Transformer: normalizer.Name(),
				Disposition: ToolMessageTransformFailed,
				Fidelity:    fidelity,
				Reason:      joinNormalizationReasons(repairReason, err.Error()),
			}
		}
		if repairReason != "" {
			fidelity = ToolMessageRepaired
		}
		disposition := ToolMessageQualifiedTransform
		if fidelity == ToolMessageExact {
			disposition = ToolMessageNoTransformNeeded
		}
		return ProviderMessageNormalizationResult{
			Messages:    msgs,
			Transformer: normalizer.Name(),
			Disposition: disposition,
			Fidelity:    fidelity,
			Reason:      repairReason,
		}
	}
	return ProviderMessageNormalizationResult{
		Disposition: ToolMessageNoQualifiedTransformer,
		Fidelity:    ToolMessageRepaired,
		Reason:      fmt.Sprintf("no qualified provider-message normalizer for format %q", input.Format),
	}
}

// ── Tool-call ID conformance ────────────────────────────────────────────────
//
// Tool-call IDs are opaque correlation keys: nothing in this codebase parses meaning out of one
// (verified -- no prefix checks, no splits). Their ONLY semantic requirement is that an assistant
// tool_call and its matching tool result agree within a single request.
//
// But they are not opaque to every CONSUMER. Mistral's chat template validates the format and
// raises inside the template:
//
//	Jinja Exception: Tool call IDs should be alphanumeric strings with length 9!
//
// which llama.cpp surfaces as a 400 before the model ever sees the request. Measured on the
// v1.7.0 Gate 3 run: 175 such events, 5 of 38 scenarios failed.
//
// The IDs come from TWO uncontrolled sources, which is why fixing our generators alone is not
// enough. Probed directly against Ministral-8B via llama.cpp, five samples:
//
//	2561782006 (10)  vJIdfyOPVLTiPdEcK5w1lpHWALostelO (32)  1 (1)
//	f4403c38-0c02-4362-a497-d804a2000d47 (36, hyphens)      5321 (4)
//
// Not one is 9-char alphanumeric -- the runtime mints IDs its own template rejects, and we cannot
// fix that upstream. The other source is ours: eight bespoke mint sites (text_%s, call_%s_%d, ...)
// used when a tool call is parsed rather than received structured.
//
// So conformance is applied HERE, at the single boundary every provider request passes through,
// rather than at eight generation sites that would still miss the model's own IDs.
//
// 9-char alphanumeric is chosen because it satisfies the strictest known consumer and is valid for
// every provider format supported here; none documents a required ID shape, and the rewrite keeps
// each request internally consistent, which is the only property that carries meaning.

const conformedToolCallIDLen = 9

func toolCallIDConforms(id string) bool {
	if len(id) != conformedToolCallIDLen {
		return false
	}
	for _, r := range id {
		if (r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') {
			return false
		}
	}
	return true
}

// conformToolCallID maps any id deterministically onto 9 alphanumeric characters. Deterministic so
// the assistant call and its tool result map identically without threading state between them.
func conformToolCallID(id string) string {
	if toolCallIDConforms(id) {
		return id
	}
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	sum := sha256.Sum256([]byte(id))
	out := make([]byte, conformedToolCallIDLen)
	for i := 0; i < conformedToolCallIDLen; i++ {
		out[i] = alphabet[int(sum[i])%len(alphabet)]
	}
	return string(out)
}

// mintTextToolCallID is the single centralized ID minting helper for text-recovered
// tool calls (KOP-185). It preserves the "text_" prefix required by
// ToolCall.RecoveredFromText() for exfil-composition provenance while deriving a
// deterministic 9-character alphanumeric suffix via conformToolCallID.
func mintTextToolCallID(seed string) string {
	return "text_" + conformToolCallID(seed)
}

// conformToolCallIDs rewrites every tool-call id in the message list. An empty id is left alone:
// absence is a different condition from a malformed value, and inventing one here would mask a
// missing correlation key rather than fix a format.
func conformToolCallIDs(msgs []Message) []Message {
	out := make([]Message, len(msgs))
	copy(out, msgs)
	for i := range out {
		if len(out[i].ToolCalls) > 0 {
			calls := make([]ToolCall, len(out[i].ToolCalls))
			copy(calls, out[i].ToolCalls)
			for j := range calls {
				if calls[j].ID != "" {
					calls[j].ID = conformToolCallID(calls[j].ID)
				}
			}
			out[i].ToolCalls = calls
		}
		if out[i].ToolCallID != "" {
			out[i].ToolCallID = conformToolCallID(out[i].ToolCallID)
		}
	}
	return out
}
