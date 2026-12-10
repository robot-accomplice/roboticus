package core

import "time"

// MemoryFactExtractionConfig sets fact extraction in idle memory curation (memory.fact_extraction).
//
// WHY. Memory did not store the facts the principal states: they stayed in session_messages,
// which memory search does not read (dreaming plan F1, issue #32). Curation now sends each
// principal message, with the assistant messages around it, to the local maintenance model and
// stores the typed facts it returns. The model and the prompt were chosen by a bake-off
// (docs/decisions/2026-12-09-fact-extraction-model.md). Every key is 0 = the default.
type MemoryFactExtractionConfig struct {
	// Disabled turns fact extraction off. Curation then records why the step did nothing.
	Disabled bool `json:"disabled,omitempty" toml:"disabled" mapstructure:"disabled"`
	// UnitsPerRun is how many principal messages one curation run extracts. The rest wait for the
	// next idle run, so a large backlog (the first run on an existing store) never holds the
	// model server for long. 0 = DefaultFactExtractionUnitsPerRun.
	UnitsPerRun int `json:"units_per_run" toml:"units_per_run" mapstructure:"units_per_run"`
	// MaxTokens caps the reply of one extraction request. 0 = DefaultFactExtractionMaxTokens.
	MaxTokens int `json:"max_tokens" toml:"max_tokens" mapstructure:"max_tokens"`
	// ContextRunes is how much of the assistant message before and after the principal message
	// the request carries. 0 = DefaultFactExtractionContextRunes.
	ContextRunes int `json:"context_runes" toml:"context_runes" mapstructure:"context_runes"`
	// MaxAttempts is how often a message whose extraction failed or did not parse is tried again.
	// A request cancelled because a turn started is not an attempt. 0 = DefaultFactExtractionMaxAttempts.
	MaxAttempts int `json:"max_attempts" toml:"max_attempts" mapstructure:"max_attempts"`
	// TurnPollMillis is how often a running extraction request checks whether a turn started; when
	// one did, the request is cancelled so the turn has the model server. 0 = DefaultFactExtractionTurnPollMillis.
	TurnPollMillis int `json:"turn_poll_millis" toml:"turn_poll_millis" mapstructure:"turn_poll_millis"`
	// ImagesDisabled turns off the description of photos the principal sent. A photo message is
	// then extracted from its text only, which for a photo without a caption is a placeholder.
	ImagesDisabled bool `json:"images_disabled,omitempty" toml:"images_disabled" mapstructure:"images_disabled"`
	// ImageMaxTokens caps the reply of one photo description request. 0 = DefaultFactExtractionImageMaxTokens.
	ImageMaxTokens int `json:"image_max_tokens" toml:"image_max_tokens" mapstructure:"image_max_tokens"`
}

// Defaults of memory.fact_extraction. The bake-off measured the request shape (max tokens,
// context) at these values.
const (
	DefaultFactExtractionUnitsPerRun    = 50
	DefaultFactExtractionMaxTokens      = 1024
	DefaultFactExtractionContextRunes   = 600
	DefaultFactExtractionMaxAttempts    = 3
	DefaultFactExtractionTurnPollMillis = 100
	// DefaultFactExtractionImageMaxTokens caps a photo description. It is twice the turn-time vision
	// cap (512): the description copies all text in the photo, and a document or receipt is long.
	DefaultFactExtractionImageMaxTokens = 1024
)

// FactExtractionSettings is MemoryFactExtractionConfig with every 0 = default key resolved.
type FactExtractionSettings struct {
	Enabled        bool
	UnitsPerRun    int
	MaxTokens      int
	ContextRunes   int
	MaxAttempts    int
	TurnPoll       time.Duration
	Images         bool
	ImageMaxTokens int
}

// Settings resolves the defaults, so they live in one place.
func (c MemoryFactExtractionConfig) Settings() FactExtractionSettings {
	return FactExtractionSettings{
		Enabled:        !c.Disabled,
		UnitsPerRun:    orDefault(c.UnitsPerRun, DefaultFactExtractionUnitsPerRun),
		MaxTokens:      orDefault(c.MaxTokens, DefaultFactExtractionMaxTokens),
		ContextRunes:   orDefault(c.ContextRunes, DefaultFactExtractionContextRunes),
		MaxAttempts:    orDefault(c.MaxAttempts, DefaultFactExtractionMaxAttempts),
		TurnPoll:       time.Duration(orDefault(c.TurnPollMillis, DefaultFactExtractionTurnPollMillis)) * time.Millisecond,
		Images:         !c.ImagesDisabled,
		ImageMaxTokens: orDefault(c.ImageMaxTokens, DefaultFactExtractionImageMaxTokens),
	}
}
