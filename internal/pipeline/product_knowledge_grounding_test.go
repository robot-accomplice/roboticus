// Code organization: part of package pipeline, split by responsibility (~500-line cap).

package pipeline

import (
	"context"
	"testing"

	"roboticus/internal/pipeline/turndiag"
	"roboticus/internal/productknowledge"
)

type stubGrounder struct{ g productknowledge.Grounding }

func (s stubGrounder) Ground(context.Context, string) productknowledge.Grounding { return s.g }

func groundingEvents(pc *pipelineContext) []turndiag.TurnDiagnosticEvent {
	var out []turndiag.TurnDiagnosticEvent
	_, events := pc.dr.Finish("")
	for _, e := range events {
		if e.Type == "product_knowledge_grounding" {
			out = append(out, e)
		}
	}
	return out
}

// The stage puts a granted passage on the session, and records the decision with what decided it.
// The tightened continuity_benchmark_threshold_recall check reads this event: a PASS must come from
// a grounded turn, not from the model guessing a common default.
func TestGroundProductKnowledge_GrantedPassageReachesTheSession(t *testing.T) {
	granted := productknowledge.Grounding{
		Text:  "[Source-backed Roboticus documentation, docs/wiki/Local-Models-And-Hosting.md]\n... pass floor of `0.50` ...",
		Best:  productknowledge.Passage{Path: "docs/wiki/Local-Models-And-Hosting.md", Text: "... pass floor of `0.50` ..."},
		Score: 0.845, Threshold: 0.82, Candidates: 4, Reason: "best passage at or above threshold",
	}
	pipe := New(PipelineDeps{ProductKnowledge: stubGrounder{granted}})
	pc := newSkillStageContext()
	pipe.groundProductKnowledge(context.Background(), pc)
	if got := pc.session.ProductKnowledgeGrounding(); got != granted.Text {
		t.Fatalf("session grounding = %q", got)
	}
	ev := groundingEvents(pc)
	if len(ev) != 1 || ev[0].Details["grounded"] != true || ev[0].Details["source_path"] != granted.Best.Path {
		t.Fatalf("decision not recorded with its source: %+v", ev)
	}
}

// A decline clears the previous turn's passage and is recorded with its score, so the threshold can
// be audited on live turns.
func TestGroundProductKnowledge_DeclineClearsAndIsRecorded(t *testing.T) {
	pipe := New(PipelineDeps{ProductKnowledge: stubGrounder{productknowledge.Grounding{
		Score: 0.70, Threshold: 0.82, Candidates: 3, Reason: "best passage below threshold",
	}}})
	pc := newSkillStageContext()
	pc.session.SetProductKnowledgeGrounding("stale passage from the previous turn")
	pipe.groundProductKnowledge(context.Background(), pc)
	if got := pc.session.ProductKnowledgeGrounding(); got != "" {
		t.Fatalf("a declined turn kept a passage: %q", got)
	}
	ev := groundingEvents(pc)
	if len(ev) != 1 || ev[0].Details["grounded"] != false || ev[0].Details["score"] != 0.70 {
		t.Fatalf("decline not recorded with its score: %+v", ev)
	}
}

// With no grounder wired, the stage still clears the session and records nothing.
func TestGroundProductKnowledge_NoGrounderClears(t *testing.T) {
	pipe := New(PipelineDeps{})
	pc := newSkillStageContext()
	pc.session.SetProductKnowledgeGrounding("stale")
	pipe.groundProductKnowledge(context.Background(), pc)
	if pc.session.ProductKnowledgeGrounding() != "" || len(groundingEvents(pc)) != 0 {
		t.Fatal("no grounder: the session must be cleared and nothing recorded")
	}
}
