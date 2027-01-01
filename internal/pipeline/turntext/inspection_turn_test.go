package turntext

import "testing"

func TestLooksLikeFocusedInspectionTurn_ReturnToTopicUsesPriorToolFactsIsSynthesis(t *testing.T) {
	content := "Return to the original topic. What did we narrow the Roboticus technical-debt discussion down to, what docs/filesystem tool-backed facts interrupted us, and how should those facts affect the recommendation?"
	if LooksLikeFocusedInspectionTurn(content, true) {
		t.Fatal("return-to-topic synthesis over prior tool-backed facts should not become a fresh inspection turn")
	}
}
