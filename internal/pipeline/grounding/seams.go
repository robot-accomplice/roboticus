// Package grounding holds the seams that give a turn runtime-owned truth: the capability summary,
// the configured access, and the product knowledge. It never imports internal/pipeline.
package grounding

import (
	"context"

	"kopos/internal/productknowledge"
	"kopos/internal/session"
)

// CapabilitySummarizer provides a compact runtime-owned capability summary for
// introspection-style fast paths.
type CapabilitySummarizer interface {
	Summarize(ctx context.Context, session *session.Session, query string) string
}

// ConfiguredAccessSummarizer provides runtime-owned integration access truth
// for personal-data surfaces such as calendar and email.
type ConfiguredAccessSummarizer interface {
	SummarizeConfiguredAccess(ctx context.Context, session *session.Session, query string) string
}

// ProductKnowledgeGrounder decides whether one source-backed documentation passage is about the
// turn (productknowledge.Grounder). Every decision is recorded, granted or not.
type ProductKnowledgeGrounder interface {
	Ground(ctx context.Context, query string) productknowledge.Grounding
}

// Seams groups the grounding seams of a pipeline. A nil seam is not wired, and its stage does
// nothing.
type Seams struct {
	Capabilities     CapabilitySummarizer
	ConfiguredAccess ConfiguredAccessSummarizer
	ProductKnowledge ProductKnowledgeGrounder
}
