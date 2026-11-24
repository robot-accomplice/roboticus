package tools

import "testing"

// THE OVERRIDE MUST BE READ BY THE CLASSIFIER.
//
// WHY IT MATTERS: the three calendar write tools are OperationDataWrite, and a write normally
// returns only ids, so the class switch alone leaves their results unmarked. refuseIfBusy puts
// the clashing events into the Result on the clash path, so that result carries other people's
// event titles, descriptions, locations, organizers and attendees. Commit 875de064 stripped the
// untrusted marking from these same three tools because only the happy path was checked.
func TestOverrideIsReadByTheClassifier(t *testing.T) {
	for name := range thirdPartyTextTools {
		if !ReturnsThirdPartyText(name) {
			t.Errorf("ReturnsThirdPartyText(%q) = false; the override is not read", name)
		}
	}
	// A write tool the override does NOT name stays unmarked, so the override did not leak.
	if ReturnsThirdPartyText("write_file") {
		t.Error("write_file is now marked third-party; the override leaked to every tool")
	}
}
