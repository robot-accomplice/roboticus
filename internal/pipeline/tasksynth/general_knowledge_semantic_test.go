package tasksynth

import (
	"testing"

	"roboticus/internal/pipeline/classify"
)

// KOP-24: General-knowledge questions without lexical markers ("explain", "why", "how")
// must skip personal memory retrieval when the semantic general-knowledge head fires,
// while personal recall questions (quiet head) remain on the retrieval path.
func TestShouldRetrieveForTurn_GeneralKnowledgeSemanticHead(t *testing.T) {
	const markerlessGK = "Define eventual consistency."
	firing := classify.TurnClassification{
		Classified:             true,
		GeneralKnowledgeMargin: classify.TurnGeneralKnowledgeThreshold + 0.05,
	}
	quiet := classify.TurnClassification{
		Classified:             true,
		GeneralKnowledgeMargin: classify.TurnGeneralKnowledgeThreshold - 0.05,
	}

	retrieve, reason, _ := shouldRetrieveForTurn("question", markerlessGK, 1, 0.5, nil, "execute_directly", "simple", firing)
	if retrieve {
		t.Fatalf("expected firing general-knowledge head to skip retrieval for %q, got retrieve=true reason=%q", markerlessGK, reason)
	}

	retrieveQuiet, _, _ := shouldRetrieveForTurn("question", "What is the Wi-Fi password I asked you to store?", 1, 0.5, nil, "execute_directly", "simple", quiet)
	if !retrieveQuiet {
		t.Fatal("expected personal recall question with quiet general-knowledge head to keep memory retrieval enabled")
	}
}
