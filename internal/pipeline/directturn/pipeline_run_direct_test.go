package directturn

import (
	"testing"

	"roboticus/internal/session"
)

func TestParseDirectArchitectureInspectionIntentUsesPriorDocsRoot(t *testing.T) {
	sess := session.New("sess-arch-root", "test", "Test")
	sess.SetInspectionTargetRoots([]string{"/Users/operator/code/roboticus/docs"})

	intent, ok := parseDirectArchitectureInspectionIntent("Still in the docs tree, identify architecture-related docs you see.", sess, "/Users/operator/code/roboticus")
	if !ok {
		t.Fatal("expected direct architecture docs intent")
	}
	if intent.Root != "/Users/operator/code/roboticus/docs" || !intent.DocsOnly {
		t.Fatalf("intent = %+v", intent)
	}
}
