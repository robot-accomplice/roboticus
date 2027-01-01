// Code organization: part of package daemon, split from daemon_build.go (~500-line cap).
package daemon

import (
	"path/filepath"

	"github.com/rs/zerolog/log"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/pipeline/grounding"
	"roboticus/internal/productknowledge"
)

// loadProductKnowledge loads the product-knowledge pack, registers the search tool for it, and
// returns the grounding gate, or nil when the pack or the embedder is unavailable.
//
// The tool alone is not reached on a small local model for a question that does not name the
// product; the grounding gate puts a passage in front of the model when one is about the turn
// (productknowledge.Grounder). Without an embedder the gate cannot decide, so the turn keeps the
// tool only.
func (b *daemonBuilder) loadProductKnowledge() grounding.ProductKnowledgeGrounder {
	svc, err := productknowledge.NewServiceFromCandidates(
		productknowledge.CandidateRoots(filepath.Join(core.ConfigDir(), "product-knowledge")),
	)
	if err != nil {
		bootAdvisory("product knowledge source unavailable: the agent cannot answer questions about itself from the embedded pack", func() {
			log.Warn().Err(err).Msg("product knowledge source unavailable")
		})
		return nil
	}
	log.Info().Str("root", svc.Root()).Msg("product knowledge source loaded")
	b.tools.Register(agenttools.NewProductKnowledgeTool(svc))
	if b.embedClient == nil {
		return nil
	}
	return productknowledge.NewGrounder(svc, &productKnowledgeEmbedder{ec: b.embedClient}, productknowledge.GroundingSimilarityThreshold)
}
