package llm

import (
	"errors"
	"fmt"
	"strings"
)

// OccupancyStage names the turn phase at which a context-occupancy participant acts
// (KOP-184: Context Occupancy System).
type OccupancyStage string

const (
	OccupancyStageRequest    OccupancyStage = "request"
	OccupancyStageResult     OccupancyStage = "result"
	OccupancyStageInjection  OccupancyStage = "injection"
	OccupancyStageRetention  OccupancyStage = "retention"
	OccupancyStageBackstop   OccupancyStage = "backstop"
	OccupancyStageRelocation OccupancyStage = "relocation"
)

// Reconstructibility classifies admitted context along the reclaimability axis
// (KOP-184). Reconstructible items can be reclaimed with a cheaper breadcrumb;
// irrecoverable items (user's current message, non-idempotent receipts, camera
// captures) are protected from eviction.
type Reconstructibility string

const (
	ReconstructibilityReconstructible Reconstructibility = "reconstructible"
	ReconstructibilityIrrecoverable   Reconstructibility = "irrecoverable"
)

// OccupancyParticipant is the contract every context-occupancy participant must
// declare to be admitted to the Context Occupancy System (KOP-184).
type OccupancyParticipant struct {
	ID                 string
	Stage              OccupancyStage
	SourcePath         string
	Bound              string
	SupersessionKey    string
	Breadcrumb         string
	Category           string
	Reconstructibility Reconstructibility
}

// KnownContextKinds returns the canonical set of ContextKind accounting categories.
func KnownContextKinds() map[string]struct{} {
	return map[string]struct{}{
		ContextKindSystem:           {},
		ContextKindTools:            {},
		ContextKindMemory:           {},
		ContextKindMemoryIndex:      {},
		ContextKindToolCatalog:      {},
		ContextKindLessons:          {},
		ContextKindDynamicGrounding: {},
		ContextKindAmbient:          {},
		ContextKindExecutionOverlay: {},
		ContextKindReflection:       {},
		ContextKindTopicSummary:     {},
		ContextKindHistory:          {},
		ContextKindCurrentUser:      {},
		ContextKindUnused:           {},
	}
}

var validOccupancyStages = map[OccupancyStage]struct{}{
	OccupancyStageRequest:    {},
	OccupancyStageResult:     {},
	OccupancyStageInjection:  {},
	OccupancyStageRetention:  {},
	OccupancyStageBackstop:   {},
	OccupancyStageRelocation: {},
}

// ValidateOccupancyParticipant enforces the KOP-184 participant contract:
// every participant must declare a non-empty ID, valid stage, source path,
// token-relative bound, supersession key, breadcrumb, valid ContextKind
// category, and reconstructibility classification.
func ValidateOccupancyParticipant(p OccupancyParticipant) error {
	if strings.TrimSpace(p.ID) == "" {
		return errors.New("occupancy participant missing ID")
	}
	if _, ok := validOccupancyStages[p.Stage]; !ok {
		return fmt.Errorf("occupancy participant %q has invalid stage %q", p.ID, p.Stage)
	}
	if strings.TrimSpace(p.SourcePath) == "" {
		return fmt.Errorf("occupancy participant %q missing SourcePath", p.ID)
	}
	if strings.TrimSpace(p.Bound) == "" {
		return fmt.Errorf("occupancy participant %q missing token-relative Bound", p.ID)
	}
	if strings.TrimSpace(p.SupersessionKey) == "" {
		return fmt.Errorf("occupancy participant %q missing SupersessionKey", p.ID)
	}
	if strings.TrimSpace(p.Breadcrumb) == "" {
		return fmt.Errorf("occupancy participant %q missing Breadcrumb", p.ID)
	}
	kinds := KnownContextKinds()
	if _, ok := kinds[p.Category]; !ok {
		return fmt.Errorf("occupancy participant %q has unknown ContextKind category %q", p.ID, p.Category)
	}
	if p.Reconstructibility != ReconstructibilityReconstructible && p.Reconstructibility != ReconstructibilityIrrecoverable {
		return fmt.Errorf("occupancy participant %q has invalid Reconstructibility %q", p.ID, p.Reconstructibility)
	}
	return nil
}

// OccupancyParticipants returns the authoritative registry of all context-occupancy
// participants in stage order (KOP-184).
func OccupancyParticipants() []OccupancyParticipant {
	return []OccupancyParticipant{
		{
			ID:                 "tool_catalog_hydration",
			Stage:              OccupancyStageRequest,
			SourcePath:         "internal/agent/tools/tool_search.go",
			Bound:              "tool_search.token_budget relative to turn context window",
			SupersessionKey:    "turn_tool_surface",
			Breadcrumb:         "search_capabilities / request_tools index entry",
			Category:           ContextKindToolCatalog,
			Reconstructibility: ReconstructibilityReconstructible,
		},
		{
			ID:                 "browser_read_salience",
			Stage:              OccupancyStageResult,
			SourcePath:         "internal/browser/read_salience.go",
			Bound:              "salience-ranked element budget relative to tool-result token cap",
			SupersessionKey:    "browser_page_url",
			Breadcrumb:         "page URL, title, and top actionable element refs",
			Category:           ContextKindHistory,
			Reconstructibility: ReconstructibilityReconstructible,
		},
		{
			ID:                 "memory_reranker",
			Stage:              OccupancyStageInjection,
			SourcePath:         "internal/agent/memory/reranker.go",
			Bound:              "memory retrieval token budget relative to turn context window",
			SupersessionKey:    "turn_memory_injection",
			Breadcrumb:         "memory index pointer for targeted recall_memory lookup",
			Category:           ContextKindMemory,
			Reconstructibility: ReconstructibilityReconstructible,
		},
		{
			ID:                 "superseded_read_page_compaction",
			Stage:              OccupancyStageRetention,
			SourcePath:         "internal/agent/loop_read_compaction.go",
			Bound:              "window-relative retention threshold for superseded page reads",
			SupersessionKey:    "browser_read_page_url",
			Breadcrumb:         "compact URL + ref count stub (newer read supersedes body)",
			Category:           ContextKindHistory,
			Reconstructibility: ReconstructibilityReconstructible,
		},
		{
			ID:                 "prompt_compression_backstop",
			Stage:              OccupancyStageBackstop,
			SourcePath:         "internal/agent/context_request_assembly.go",
			Bound:              "remaining window tokens after upstream participants act",
			SupersessionKey:    "turn_history_window",
			Breadcrumb:         "session digest summary preserving protected user turns and receipts",
			Category:           ContextKindHistory,
			Reconstructibility: ReconstructibilityReconstructible,
		},
		{
			ID:                 "tool_output_relocation",
			Stage:              OccupancyStageRelocation,
			SourcePath:         "internal/agent/memory/manager_classify.go",
			Bound:              "tool_result_context_tokens relative to remaining window",
			SupersessionKey:    "tool_call_id",
			Breadcrumb:         "tool_call_id recall pointer to persisted tool output",
			Category:           ContextKindHistory,
			Reconstructibility: ReconstructibilityReconstructible,
		},
	}
}

// ErrUninitializedContextLedger is returned when a caller reads pressure or
// remaining budget from a ledger with no configured token window (KOP-184:
// a missing or stale ledger must fail loud, never read as "no pressure").
var ErrUninitializedContextLedger = errors.New("context occupancy ledger has no initialized token budget")

// ContextLedgerEntry records one participant's token delta on the live ledger.
type ContextLedgerEntry struct {
	ParticipantID string         `json:"participant_id"`
	Stage         OccupancyStage `json:"stage"`
	Category      string         `json:"category"`
	TokensBefore  int            `json:"tokens_before"`
	TokensAfter   int            `json:"tokens_after"`
	Reclaimed     int            `json:"reclaimed"`
}

// ContextLedger promotes ContextFootprint from an end-of-request report to a
// live accounting ledger passed across occupancy participants (KOP-184).
type ContextLedger struct {
	Footprint ContextFootprint     `json:"footprint"`
	Entries   []ContextLedgerEntry `json:"entries,omitempty"`
}

// NewContextLedger initializes a live ContextLedger from an initial ContextFootprint.
func NewContextLedger(fp ContextFootprint) *ContextLedger {
	if fp.Categories == nil {
		fp.Categories = make(map[string]int)
	}
	return &ContextLedger{Footprint: fp}
}

// RemainingTokens returns the live unused token budget, or
// ErrUninitializedContextLedger if the ledger is nil or has TokenBudget <= 0.
func (l *ContextLedger) RemainingTokens() (int, error) {
	if l == nil || l.Footprint.TokenBudget <= 0 {
		return 0, ErrUninitializedContextLedger
	}
	rem := l.Footprint.TokenBudget - l.Footprint.UsedTokens
	if rem < 0 {
		return 0, nil
	}
	return rem, nil
}

// Record writes a participant's token mutation back to the ledger and updates
// UsedTokens, UnusedTokens, and Category attribution in place.
func (l *ContextLedger) Record(participantID string, stage OccupancyStage, category string, before, after int) error {
	if l == nil || l.Footprint.TokenBudget <= 0 {
		return ErrUninitializedContextLedger
	}
	delta := after - before
	reclaimed := 0
	if delta < 0 {
		reclaimed = -delta
	}
	l.Footprint.UsedTokens += delta
	if l.Footprint.UsedTokens < 0 {
		l.Footprint.UsedTokens = 0
	}
	if l.Footprint.Categories == nil {
		l.Footprint.Categories = make(map[string]int)
	}
	l.Footprint.Categories[category] += delta
	if l.Footprint.Categories[category] < 0 {
		l.Footprint.Categories[category] = 0
	}
	if rem := l.Footprint.TokenBudget - l.Footprint.UsedTokens; rem > 0 {
		l.Footprint.UnusedTokens = rem
	} else {
		l.Footprint.UnusedTokens = 0
	}
	l.Entries = append(l.Entries, ContextLedgerEntry{
		ParticipantID: participantID,
		Stage:         stage,
		Category:      category,
		TokensBefore:  before,
		TokensAfter:   after,
		Reclaimed:     reclaimed,
	})
	return nil
}
