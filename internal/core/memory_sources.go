package core

import "time"

// MemorySourceExtractionConfig sets source extraction in idle memory curation
// (memory.source_extraction).
//
// WHY. Fact extraction read only the principal's messages, so the facts in mail, web pages and
// other outside-author tool results never reached memory (dreaming plan F6, decision B). Curation
// now sends each chunk of such a result to the maintenance model and stores the facts it returns,
// each with its source (docs/design/dreaming-f6-sources.md). Every key is 0 = the default.
type MemorySourceExtractionConfig struct {
	// Disabled turns the step off. Curation then records why it did nothing.
	Disabled bool `json:"disabled,omitempty" toml:"disabled" mapstructure:"disabled"`
	// UnitsPerRun is how many chunks one curation run sends. 0 = DefaultSourceExtractionUnitsPerRun.
	UnitsPerRun int `json:"units_per_run" toml:"units_per_run" mapstructure:"units_per_run"`
	// MaxTokens caps the reply of one request. 0 = DefaultFactExtractionMaxTokens.
	MaxTokens int `json:"max_tokens" toml:"max_tokens" mapstructure:"max_tokens"`
	// ChunkRunes is the length of one chunk of a tool result. 0 = DefaultSourceExtractionChunkRunes.
	ChunkRunes int `json:"chunk_runes" toml:"chunk_runes" mapstructure:"chunk_runes"`
	// MaxChunks is how many chunks of one tool result are sent; the record of a longer result says
	// how many chunks it had. 0 = DefaultSourceExtractionMaxChunks.
	MaxChunks int `json:"max_chunks" toml:"max_chunks" mapstructure:"max_chunks"`
	// RequestRunes cuts the principal's message that goes with each chunk.
	// 0 = DefaultFactExtractionContextRunes.
	RequestRunes int `json:"request_runes" toml:"request_runes" mapstructure:"request_runes"`
	// MaxAttempts is how often a chunk whose request failed or did not parse is tried again. A
	// request cancelled because a turn started is not an attempt. 0 = DefaultFactExtractionMaxAttempts.
	MaxAttempts int `json:"max_attempts" toml:"max_attempts" mapstructure:"max_attempts"`
}

// Defaults of memory.source_extraction.
const (
	DefaultSourceExtractionUnitsPerRun = 50
	// DefaultSourceExtractionChunkRunes is about 1,500 tokens: four times the principal unit, still a
	// small request next to a chat prompt.
	DefaultSourceExtractionChunkRunes = 6000
	// DefaultSourceExtractionMaxChunks covers 384,000 runes of one result. The longest measured
	// result (a 7-day mailbox listing) was 263,845.
	DefaultSourceExtractionMaxChunks = 64
)

// SourceExtractionSettings is MemorySourceExtractionConfig with every 0 = default key resolved.
type SourceExtractionSettings struct {
	Enabled      bool
	UnitsPerRun  int
	MaxTokens    int
	ChunkRunes   int
	MaxChunks    int
	RequestRunes int
	MaxAttempts  int
}

// Settings resolves the defaults, so they live in one place.
func (c MemorySourceExtractionConfig) Settings() SourceExtractionSettings {
	return SourceExtractionSettings{
		Enabled:      !c.Disabled,
		UnitsPerRun:  orDefault(c.UnitsPerRun, DefaultSourceExtractionUnitsPerRun),
		MaxTokens:    orDefault(c.MaxTokens, DefaultFactExtractionMaxTokens),
		ChunkRunes:   orDefault(c.ChunkRunes, DefaultSourceExtractionChunkRunes),
		MaxChunks:    orDefault(c.MaxChunks, DefaultSourceExtractionMaxChunks),
		RequestRunes: orDefault(c.RequestRunes, DefaultFactExtractionContextRunes),
		MaxAttempts:  orDefault(c.MaxAttempts, DefaultFactExtractionMaxAttempts),
	}
}

// MemoryReviewConfig sets the review queue of memory candidates made from outside-author text
// (memory.review).
//
// WHY. Only `kopos memory review` resolved the queue, and items waited there for weeks. A pending
// item now expires, and the operator gets one notice for each new item (dreaming plan F6).
type MemoryReviewConfig struct {
	// ExpiryHours is how long a candidate waits for a decision before it expires.
	// 0 = DefaultMemoryReviewExpiryHours.
	ExpiryHours int `json:"expiry_hours" toml:"expiry_hours" mapstructure:"expiry_hours"`
}

// DefaultMemoryReviewExpiryHours is one week.
const DefaultMemoryReviewExpiryHours = 168

// Expiry returns how long a candidate waits before it expires.
func (c MemoryReviewConfig) Expiry() time.Duration {
	return time.Duration(orDefault(c.ExpiryHours, DefaultMemoryReviewExpiryHours)) * time.Hour
}
