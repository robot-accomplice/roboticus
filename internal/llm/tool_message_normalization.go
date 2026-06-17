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
