// Code organization: part of package pipeline, split by responsibility (~500-line cap).

package pipeline

import "context"

// groundProductKnowledge puts one source-backed documentation passage in front of the model when
// the grounder judges it about this turn (productknowledge.Grounder says why), and records every
// decision with its score, so the threshold can be audited on live turns. The session is cleared
// first: a passage belongs to the turn it was granted for.
func (p *Pipeline) groundProductKnowledge(ctx context.Context, pc *pipelineContext) {
	pc.session.SetProductKnowledgeGrounding("")
	if p.grounding.ProductKnowledge == nil {
		return
	}
	g := p.grounding.ProductKnowledge.Ground(ctx, pc.content)
	pc.session.SetProductKnowledgeGrounding(g.Text)
	if pc.dr == nil {
		return
	}
	grounded := g.Text != ""
	status, summary := "info", "no documentation passage was close enough to ground the turn"
	if grounded {
		status, summary = "ok", "a source-backed documentation passage grounds the turn"
	}
	pc.dr.RecordEvent("product_knowledge_grounding", status, summary,
		"The framework checked whether its own documentation answers this turn, and added the passage to the prompt only if it was close enough.",
		map[string]any{
			"grounded":    grounded,
			"score":       g.Score,
			"threshold":   g.Threshold,
			"candidates":  g.Candidates,
			"source_path": g.Best.Path,
			"reason":      g.Reason,
			"passage":     g.Best.Text,
		})
}
