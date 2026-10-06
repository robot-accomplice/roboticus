package productknowledge

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// stubEmbedder makes the query and every document point the same way or at right angles, so a test
// sets the similarity a passage gets without depending on what the passage says.
type stubEmbedder struct {
	aligned  bool
	fail     bool
	docCalls int
}

func (s *stubEmbedder) EmbedQuery(context.Context, string) ([]float32, error) {
	if s.fail {
		return nil, errors.New("down")
	}
	return []float32{1, 0}, nil
}

func (s *stubEmbedder) EmbedDocument(context.Context, string) ([]float32, error) {
	s.docCalls++
	if s.aligned {
		return []float32{1, 0}, nil
	}
	return []float32{0, 1}, nil
}

const passFloorQuestion = "By the way, what default quality threshold should count as pass for benchmark rows?"

func testService(t *testing.T) *Service {
	t.Helper()
	svc, err := NewServiceFromCandidates(CandidateRoots(""))
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

// The lexical index must propose the passage that answers the recorded question, or no gate can
// ground it.
func TestCandidatePassages_ProposeTheAnswer(t *testing.T) {
	var found bool
	for _, p := range testService(t).CandidatePassages(passFloorQuestion) {
		if strings.Contains(p.Text, "0.50") {
			found = true
		}
	}
	if !found {
		t.Fatal("no candidate passage carries the 0.50 pass floor")
	}
}

func TestGrounder_GroundsAtOrAboveTheThreshold(t *testing.T) {
	g := NewGrounder(testService(t), &stubEmbedder{aligned: true}, GroundingSimilarityThreshold)
	r := g.Ground(context.Background(), passFloorQuestion)
	if r.Text == "" || !strings.Contains(r.Text, r.Best.Path) || !strings.Contains(r.Text, r.Best.Text) {
		t.Fatalf("an aligned passage did not ground with its source: %+v", r)
	}
}

// A decline still says what was scored and why, so a below-bar turn can be audited.
func TestGrounder_DeclinesBelowTheThresholdAndSaysWhy(t *testing.T) {
	g := NewGrounder(testService(t), &stubEmbedder{aligned: false}, GroundingSimilarityThreshold)
	r := g.Ground(context.Background(), passFloorQuestion)
	if r.Text != "" {
		t.Fatalf("a passage below the threshold grounded: %q", r.Text)
	}
	if r.Candidates == 0 || r.Best.Path == "" || r.Reason == "" {
		t.Fatalf("a decline must record what was scored and why: %+v", r)
	}
}

func TestGrounder_EmbedderFailureGroundsNothing(t *testing.T) {
	g := NewGrounder(testService(t), &stubEmbedder{fail: true}, GroundingSimilarityThreshold)
	if r := g.Ground(context.Background(), passFloorQuestion); r.Text != "" || r.Reason == "" {
		t.Fatalf("embedder failure: %+v", r)
	}
	var nilG *Grounder
	if r := nilG.Ground(context.Background(), passFloorQuestion); r.Text != "" {
		t.Fatalf("a nil grounder grounded: %+v", r)
	}
}

// The pack is static: a passage is embedded once however many turns score against it.
func TestGrounder_EmbedsEachPassageOnce(t *testing.T) {
	emb := &stubEmbedder{aligned: true}
	g := NewGrounder(testService(t), emb, GroundingSimilarityThreshold)
	g.Ground(context.Background(), passFloorQuestion)
	first := emb.docCalls
	g.Ground(context.Background(), passFloorQuestion)
	if emb.docCalls != first {
		t.Fatalf("passages re-embedded: %d calls, then %d", first, emb.docCalls)
	}
}
