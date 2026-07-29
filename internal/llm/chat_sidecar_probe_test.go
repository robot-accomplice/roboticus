package llm

// Code organization: test file split by responsibility (~500-line cap).

import "testing"

// The generation gate tests whether output DERIVED FROM THE PROMPT, not whether a model can spell.
//
// THE DEFECT THIS PINS, from a real run. "roboticus" is a neologism no tokenizer holds as one
// token. A 1.5B answered "roboricus", one substituted character, and the gate concluded the host
// had "never passed generation validation" and fell back, taking a working model offline. Exact
// matching measures spelling of an invented proper noun; the property the gate exists for is
// liveness, distinguishing a serving host from a dead one, an embedding-only build, or the wrong
// endpoint. "roboricus" answers that beyond doubt.
//
// It matters beyond one model: the smaller the model the likelier the typo, so an exact match
// silently raises the floor on what can serve locally, which is the opposite of the direction this
// product is going.
func TestEvaluateSidecarGenerationProbe_AcceptsANearMissAndStillRejectsGarbage(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content string
		live    bool
	}{
		{"exact", "roboticus", true},
		{"THE OBSERVED FAILURE: one substituted character", "roboricus", true},
		{"a dropped character", "robotcus", true},
		{"embedded in a sentence, as instructed-but-chatty models do", "Sure! roboticus", true},
		{"case and punctuation are not the model's fault", "Roboticus.", true},

		{"a dead or wrong-endpoint host says something unrelated", "hello there", false},
		{"an embedding-only build returns numbers", "0.0123 0.9981 0.4412", false},
		{"a different word of similar length is not an attempt at it", "ridiculous", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := evaluateSidecarGenerationProbe(tc.content, "")
			if tc.live && err != nil {
				t.Fatalf("a live host was rejected on %q: %v. That takes a working model offline",
					tc.content, err)
			}
			if !tc.live && err == nil {
				t.Fatalf("%q passed the liveness gate; the gate has to keep catching a host that "+
					"is up but not generating on-prompt", tc.content)
			}
		})
	}
}

// A thinking model routes its answer through reasoning_content and can return empty content within
// a small probe budget. That is a live host, and the token is not required of it.
func TestEvaluateSidecarGenerationProbe_ThinkingModelIsLiveWithoutTheToken(t *testing.T) {
	if err := evaluateSidecarGenerationProbe("", "the user wants me to emit a single word"); err != nil {
		t.Fatalf("a thinking model with reasoning and no content is LIVE: %v", err)
	}
	if err := evaluateSidecarGenerationProbe("", ""); err == nil {
		t.Fatal("neither content nor reasoning means the process is up but not generating")
	}
}
