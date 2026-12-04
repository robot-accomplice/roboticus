// scratchpad_distill.go implements the distillation half of the scratchpad lifecycle (GH KOP-22 (#253)):
// active -> archived (forensic) -> DISTILLED -> husk reclaimed.
//
// Distillation is a ROUTER, and it is where the three-store boundary earns itself. An archived pad
// is a mixed bag: some of what it holds is a durable FACT, some is durable STRUCTURE, some is a
// procedural LESSON, and most of it is scaffolding worth nothing once the task is over. Routing
// each finding to the store that actually owns it is what stops the archive becoming the place
// knowledge goes to die.
//
// The division of labour is deliberate and follows the use-the-model-only-for-judgment rule:
// EXTRACTION AND CLASSIFICATION are judgment work and belong to the model; ROUTING, retention, and
// the audit record are deterministic and belong to code. The model never decides where something
// is written, only what kind of thing it is.
package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/rs/zerolog/log"
)

// Distillation verdict kinds. These are the three durable homes plus the honest fourth answer,
// which is the common one: most of a finished scratchpad is scaffolding.
const (
	DistillFact      = "fact"      // a durable semantic fact -> semantic_memory
	DistillStructure = "structure" // durable structure (e.g. a proven link graph) -> the agent vault
	DistillLesson    = "lesson"    // a procedural lesson -> procedural_memory
	DistillDiscard   = "discard"   // task scaffolding with no durable value
)

// DistilledFinding is one piece of durable value the model claims to have found in a pad.
type DistilledFinding struct {
	Kind    string `json:"kind"`              // one of the Distill* constants
	Key     string `json:"key"`               // short stable handle (a semantic key, a procedure name)
	Value   string `json:"value"`             // the durable content itself
	Why     string `json:"why,omitempty"`     // why it is durable; recorded for audit, never acted on
	Sources []int  `json:"sources,omitempty"` // 1-based indices of the pad entries it came from
}

// ScratchpadDistiller extracts durable findings from an archived pad's entries. It is the judgment
// seam: implementations call a model. A nil distiller disables distillation entirely rather than
// falling back to a heuristic -- guessing which findings are durable and writing them into
// permanent memory is worse than not distilling at all.
type ScratchpadDistiller interface {
	DistillScratchpad(ctx context.Context, entries []string) ([]DistilledFinding, error)
}

// DistillationRouting is the auditable record of what a distillation did, stored on the archive row.
// It names both what was routed and what was refused, because a router that silently drops findings
// it cannot place is indistinguishable from one that never found any.
type DistillationRouting struct {
	Routed   []RoutedFinding `json:"routed"`
	Declined []RoutedFinding `json:"declined,omitempty"`
}

// RoutedFinding records one finding's disposition.
type RoutedFinding struct {
	Kind        string `json:"kind"`
	Key         string `json:"key"`
	Destination string `json:"destination"`
	Reason      string `json:"reason,omitempty"` // why it was declined; empty when routed
}

// Routing destinations. Deterministic: the model classifies, this table decides.
const (
	destSemanticMemory   = "semantic_memory"
	destProceduralMemory = "procedural_memory"
	destNone             = "none"
	// destReviewQueue: held for the operator because the pad entry was tagged untrusted (KOP-311).
	destReviewQueue = "memory_review_queue"
)

// DistillArchivedScratchpad extracts durable value from one archived pad and routes it. It returns
// the routing record it wrote.
//
// The pad's BODY is deliberately left intact. Marking and reclaiming are separate steps so a
// distillation can be audited against the source it came from; reclaiming the husk is the
// retention pass's job, under the operator's window, not this function's.
func (mm *Manager) DistillArchivedScratchpad(ctx context.Context, distiller ScratchpadDistiller, pad ArchivedScratchpad) (*DistillationRouting, error) {
	if mm.store == nil {
		return nil, nil
	}
	if distiller == nil {
		return nil, fmt.Errorf("scratchpad distillation: no distiller configured (extraction is judgment work; it is not guessed)")
	}
	if pad.State == ScratchpadDistilled {
		return nil, nil // already routed; re-running would duplicate durable writes
	}
	entries := splitPadEntries(pad.Content)
	if len(entries) == 0 {
		return nil, nil
	}
	findings, err := distiller.DistillScratchpad(ctx, entries)
	if err != nil {
		return nil, fmt.Errorf("scratchpad distillation: %w", err)
	}

	routing := &DistillationRouting{}
	for _, f := range findings {
		routed, dest, reason := mm.routeFinding(ctx, pad, f)
		rec := RoutedFinding{Kind: f.Kind, Key: f.Key, Destination: dest, Reason: reason}
		if routed {
			routing.Routed = append(routing.Routed, rec)
		} else {
			routing.Declined = append(routing.Declined, rec)
		}
	}
	if err := mm.MarkScratchpadDistilled(ctx, pad.ID, routing); err != nil {
		return routing, err
	}
	log.Info().Str("pad", pad.ID).Int("routed", len(routing.Routed)).Int("declined", len(routing.Declined)).
		Msg("distilled an archived scratchpad")
	return routing, nil
}

// routeFinding writes one finding to the store that owns its kind. Routing is CODE's decision, not
// the model's: the model says what kind of thing it found, and this table says where that kind
// lives. An unrecognized kind is declined rather than guessed at -- writing a misclassified finding
// into permanent memory is the failure mode that matters here, and it is not self-correcting.
func (mm *Manager) routeFinding(ctx context.Context, pad ArchivedScratchpad, f DistilledFinding) (routed bool, destination, reason string) {
	key := strings.TrimSpace(f.Key)
	value := strings.TrimSpace(f.Value)
	if key == "" || value == "" {
		return false, destNone, "finding has no key or no value"
	}
	// A pad entry written in a turn that read outside-author text is tagged (KOP-311). What the
	// distiller found in it is held for the operator, not written.
	untrustedSource := UntrustedSourceFromTags(pad.Tags)
	switch strings.ToLower(strings.TrimSpace(f.Kind)) {
	case DistillFact:
		if untrustedSource != "" {
			mm.holdForReview(ctx, ReviewCandidate{Layer: ReviewLayerSemantic, Origin: ReviewOriginDistillation,
				Category: "scratchpad_distilled", Key: key, Value: value, Provenance: ProvenanceDistilled, UntrustedSource: untrustedSource})
			return true, destReviewQueue, ""
		}
		// DISTILLED provenance, carried on the row rather than encoded in the category string. The
		// category said "scratchpad_distilled" and recall never rendered it, so the marker existed
		// and reached nobody -- and procedural_memory below carried no marker at all (KOP-109 (#343)).
		mm.storeSemanticMemory(ctx, "scratchpad_distilled", key, value, ProvenanceDistilled)
		return true, destSemanticMemory, ""

	case DistillLesson:
		if untrustedSource != "" {
			mm.holdForReview(ctx, ReviewCandidate{Layer: ReviewLayerProcedural, Origin: ReviewOriginDistillation,
				Key: key, Value: value, Provenance: ProvenanceDistilled, UntrustedSource: untrustedSource})
			return true, destReviewQueue, ""
		}
		// Through the NAMED sink, which scrubs at the write. The inline INSERT this replaces put
		// model-derived content into a model-readable table unredacted, while the fact branch above
		// was protected only because storeSemanticMemory happened to be a sink the gate watches.
		if err := mm.storeProceduralMemory(ctx, key, value, ProvenanceDistilled); err != nil {
			return false, destProceduralMemory, "write failed: " + err.Error()
		}
		return true, destProceduralMemory, ""

	case DistillStructure:
		// The durable home for structure is the agent vault knowledge graph, which does not exist
		// yet (roadmap KOP-34 (#266)). Routing structure into semantic memory instead would put it in a
		// store that cannot represent it and would have to be migrated back out later, so it is
		// DECLINED and the pad keeps its body: the finding stays recoverable from the archive when
		// the real destination lands, rather than being silently dropped or silently misfiled.
		return false, destNone, "no destination yet: the agent vault knowledge graph (KOP-34 (#266)) is not built; the pad retains this finding"

	case DistillDiscard, "":
		return false, destNone, "task scaffolding with no durable value"

	default:
		return false, destNone, "unrecognized finding kind " + f.Kind
	}
}

// splitPadEntries turns an archived pad's stored body into the entries the model classifies over.
// One archive row is one pad entry today, so this is a single-element slice; it exists so the
// distiller's contract is entry-oriented rather than assuming the storage shape.
func splitPadEntries(content string) []string {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return nil
	}
	return []string{trimmed}
}

// ParseDistilledFindings decodes a model's distillation response. It is tolerant of the surrounding
// prose models wrap JSON in, and it REFUSES on malformed output rather than salvaging: a partial
// parse would write half-understood findings into permanent memory.
func ParseDistilledFindings(raw string) ([]DistilledFinding, error) {
	trimmed := strings.TrimSpace(raw)
	start := strings.Index(trimmed, "[")
	end := strings.LastIndex(trimmed, "]")
	if start < 0 || end <= start {
		return nil, fmt.Errorf("distillation response contains no JSON array")
	}
	var findings []DistilledFinding
	if err := json.Unmarshal([]byte(trimmed[start:end+1]), &findings); err != nil {
		return nil, fmt.Errorf("distillation response is not valid JSON: %w", err)
	}
	return findings, nil
}
