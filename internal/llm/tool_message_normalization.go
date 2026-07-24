package llm

import (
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
				Reason:      err.Error(),
			}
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
		}
	}
	return ProviderMessageNormalizationResult{
		Disposition: ToolMessageNoQualifiedTransformer,
		Fidelity:    ToolMessageRepaired,
		Reason:      fmt.Sprintf("no qualified provider-message normalizer for format %q", input.Format),
	}
}
