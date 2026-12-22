package skills

import (
	"context"
	"errors"
	"testing"
)

// stubEmbedder returns controlled, deterministic vectors so the semantic gate
// can be exercised without a real embedding model. Each registered text maps to
// a fixed unit-ish vector; unregistered text maps to an orthogonal "far" vector
// so it scores ~0 cosine against everything registered. An errText forces an
// embedding error to exercise the graceful-degradation path.
type stubEmbedder struct {
	vecs    map[string][]float32
	errText string
}

func newStubEmbedder() *stubEmbedder {
	return &stubEmbedder{vecs: map[string][]float32{}}
}

func (s *stubEmbedder) set(text string, vec []float32) *stubEmbedder {
	s.vecs[text] = vec
	return s
}

func (s *stubEmbedder) Embed(_ context.Context, text string) ([]float32, error) {
	if s.errText != "" && text == s.errText {
		return nil, errors.New("forced embed failure")
	}
	if v, ok := s.vecs[text]; ok {
		return v, nil
	}
	// Unregistered: a direction orthogonal to the registered axes below, so its
	// cosine to any registered vector is ~0 (far below threshold).
	return []float32{0, 0, 1}, nil
}

// gholaDesc is the ghola skill description the operator cited as the semantic
// anchor: activation should follow this topic, not incidental keyword hits.
const gholaDesc = "Use the ghola CLI for HTTP fetches, downloads, and API testing"

// gholaSemanticSkill is a ghola-like skill carrying both the over-broad lexical
// triggers AND a real description, so it can pass the lexical pre-filter and
// then be judged semantically.
func gholaSemanticSkill() *Skill {
	return &Skill{
		Type: Instruction,
		Manifest: Manifest{
			Name:        "ghola",
			Description: gholaDesc,
			Triggers:    Trigger{Keywords: []string{"ghola", "url", "http", "api", "download", "fetch", "request", "endpoint"}},
			Priority:    1,
		},
		Body: "Use ghola to make HTTP requests from the command line.",
	}
}

// Vectors on a shared axis: the description and an on-topic paraphrase point the
// same way (cosine 1.0 → activates); an off-topic turn points orthogonally
// (cosine 0 → rejected). A boundary vector is tuned to sit just above/below the
// activation threshold.
var (
	descAxis    = []float32{1, 0, 0}
	onTopicAxis = []float32{1, 0, 0} // identical direction → cosine 1.0
	offTopicVec = []float32{0, 1, 0} // orthogonal to desc → cosine 0
)

// TestSemantic_ActivatesOnParaphrase: a turn semantically about the skill (high
// cosine to its description) activates even when it does NOT obviously trip the
// lexical signals beyond the pre-filter — the semantic layer confirms relevance.
func TestSemantic_ActivatesOnParaphrase(t *testing.T) {
	skill := gholaSemanticSkill()
	// The turn lexically qualifies (two distinct triggers: "download" + "api"),
	// and is semantically on-topic.
	turn := "download the api response for me"
	emb := newStubEmbedder().
		set(gholaDesc, descAxis).
		set(turn, onTopicAxis)

	m := newSemanticMatcherForTest([]*Skill{skill}, emb)
	if got := m.Match(turn); got == nil {
		t.Fatalf("semantically on-topic turn %q should activate ghola", turn)
	}
}

// TestSemantic_RejectsLexicalButOffTopic: a turn that PASSES the lexical
// pre-filter (>= 2 distinct triggers) but is semantically unrelated (low cosine)
// must NOT activate. This is the strengthening the operator asked for: lexical
// incidental hits are rejected by the semantic gate.
func TestSemantic_RejectsLexicalButOffTopic(t *testing.T) {
	skill := gholaSemanticSkill()
	// "fetch" + "data"(not a trigger) + "request" → two distinct triggers
	// ("fetch","request"): clears the lexical bar, but the meaning is unrelated.
	turn := "fetch the kids and request a table for dinner"
	emb := newStubEmbedder().
		set(gholaDesc, descAxis).
		set(turn, offTopicVec)

	m := newSemanticMatcherForTest([]*Skill{skill}, emb)
	if got := m.Match(turn); got != nil {
		t.Fatalf("lexically-incidental, off-topic turn %q must NOT activate ghola, got %q", turn, got.Name())
	}
	// Sanity: the SAME turn DOES activate under lexical-only (no embedder),
	// proving the semantic gate is what rejected it (not the pre-filter).
	mLex := NewMatcher([]*Skill{skill})
	if got := mLex.Match(turn); got == nil {
		t.Fatalf("lexical-only must still activate %q (two distinct triggers); semantic is the differentiator", turn)
	}
}

// TestSemantic_GracefulDegradation_NilEmbedder: with no embedder, activation is
// exactly the lexical result. Re-runs the headline Iran regression and the
// multi-trigger activation under newSemanticMatcherForTest(nil) to prove the nil path
// == the lexical gate.
func TestSemantic_GracefulDegradation_NilEmbedder(t *testing.T) {
	skill := gholaSemanticSkill()
	m := newSemanticMatcherForTest([]*Skill{skill}, nil)

	// Iran regression: single common-word ("fetch") must not activate.
	if got := m.Match("Why don't you fetch up to date headlines on the subject"); got != nil {
		t.Errorf("nil-embedder path must match lexical gate: incidental common word must not activate, got %q", got.Name())
	}
	// Two distinct triggers must still activate on the lexical floor.
	if got := m.Match("fetch this url for me"); got == nil {
		t.Error("nil-embedder path must match lexical gate: two distinct triggers should activate")
	}
}

// TestSemantic_GracefulDegradation_EmbedError: when embedding the turn fails,
// the candidate keeps its lexical pass rather than being dropped.
func TestSemantic_GracefulDegradation_EmbedError(t *testing.T) {
	skill := gholaSemanticSkill()
	turn := "fetch this url for me" // two distinct triggers → lexical pass
	emb := newStubEmbedder().set(gholaDesc, descAxis)
	emb.errText = turn // turn embedding fails

	m := newSemanticMatcherForTest([]*Skill{skill}, emb)
	if got := m.Match(turn); got == nil {
		t.Fatalf("embed error must degrade to the lexical pass, not drop the candidate (turn %q)", turn)
	}
}

// TestSemantic_ThresholdBoundary: a cosine just below the threshold rejects; at
// or above accepts. Uses a 2-D vector whose cosine to the description axis is a
// controlled value bracketing SkillActivationSimilarityThreshold.
func TestSemantic_ThresholdBoundary(t *testing.T) {
	skill := gholaSemanticSkill()
	turn := "download this api payload" // lexical pass: download + api

	// cosine([1,0],[c, s]) where the vector is a unit vector at angle θ equals c.
	// Build below- and at-threshold turn vectors directly as their cosine value
	// on the x-axis with a y-component to keep them unit-length.
	below := unitAtCosine(SkillActivationSimilarityThreshold - 0.05)
	atThresh := unitAtCosine(SkillActivationSimilarityThreshold)

	t.Run("below rejects", func(t *testing.T) {
		emb := newStubEmbedder().set(gholaDesc, []float32{1, 0}).set(turn, below)
		m := newSemanticMatcherForTest([]*Skill{skill}, emb)
		if got := m.Match(turn); got != nil {
			sim := cosineSimilarity(below, []float32{1, 0})
			t.Fatalf("cosine %.4f < threshold %.4f must reject, got %q", sim, SkillActivationSimilarityThreshold, got.Name())
		}
	})
	t.Run("at threshold accepts", func(t *testing.T) {
		emb := newStubEmbedder().set(gholaDesc, []float32{1, 0}).set(turn, atThresh)
		m := newSemanticMatcherForTest([]*Skill{skill}, emb)
		if got := m.Match(turn); got == nil {
			sim := cosineSimilarity(atThresh, []float32{1, 0})
			t.Fatalf("cosine %.4f >= threshold %.4f must accept", sim, SkillActivationSimilarityThreshold)
		}
	})
}

func newSemanticMatcherForTest(skills []*Skill, embedder RelevanceEmbedder) *Matcher {
	m := NewMatcher(skills)
	m.SetEmbedder(embedder)
	return m
}

// unitAtCosine returns a 2-D unit vector whose cosine similarity to [1,0] equals
// the given target (within float precision): [target, sqrt(1-target^2)].
func unitAtCosine(target float64) []float32 {
	y := 0.0
	if 1-target*target > 0 {
		y = sqrtF(1 - target*target)
	}
	return []float32{float32(target), float32(y)}
}

func sqrtF(x float64) float64 {
	// local sqrt to avoid an extra import in a tiny test helper
	if x <= 0 {
		return 0
	}
	z := x
	for i := 0; i < 40; i++ {
		z = (z + x/z) / 2
	}
	return z
}
