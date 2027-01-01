package daemon

import (
	"slices"
	"testing"

	"roboticus/internal/agent/tools"
	"roboticus/internal/session"
)

// TestWorkflowRecording_PinsAPersistenceToolOntoTheSurface is why the shaping obligation was inert.
//
// MEASURED (gate turn, 2026-08-10 18:51, prod): the selected surface for the KOP-96 (#330) web workflow was
//
//	http_fetch, ghola, browser_navigate, browser_read_page, browser_screenshot, browser_tabs,
//	browser_switch_tab, request_tools, recall_memory, browser_click, browser_type,
//	browser_set_file_input, browser_close_tab
//
// Thirteen tools, every one of them read or actuate. NOT ONE can persist anything. So the agent
// could not record as it goes even had it wanted to, and the recording obligation correctly
// declined to fire - an obligation the surface cannot satisfy is a defect, not guidance.
//
// This is the FOURTH instance of a pattern already documented three times in resolvedSearchConfig:
// the embedding ranker prunes a tool for low relevance to the task CONTENT ("find a job"), the
// policy meanwhile requires the capability, and the model is told to do something it never receives
// the means to do. Artifact-write, delegation and scheduling all needed the same pin.
func TestWorkflowRecording_PinsAPersistenceToolOntoTheSurface(t *testing.T) {
	sess := session.New("s-wf", "a", "Bot")
	sess.AddUserMessage("find roles and record each shortlisted one")
	sess.SetRequiredActionEvidence([]string{string(tools.OperationWebRead)})

	if !workflowRecordingApplies(sess) {
		t.Fatal("a web-workflow turn must be recognised as one that needs to bank progress")
	}
	pinned := registeredArtifactWriteToolNames([]string{"browser_read_page", "write_file", "recall_memory"})
	if !slices.Contains(pinned, "write_file") {
		t.Fatalf("the persistence tool must be pinnable by operation class; got %v", pinned)
	}
}

// The trigger is ONE fact shared by the pin and the obligation. If they could disagree, the surface
// and the instruction would drift apart - which is the defect class this whole day was spent on.
func TestWorkflowRecording_PinAndObligationShareOneTrigger(t *testing.T) {
	plain := session.New("s-plain", "a", "Bot")
	plain.AddUserMessage("what is 2+2?")
	if workflowRecordingApplies(plain) {
		t.Error("a one-shot question must not be treated as a workflow needing durable progress")
	}
	// Obligation and pin must agree on the same session.
	obligations := buildTurnProofObligations(plain, defsFor("write_file"))
	if workflowRecordingApplies(plain) != containsRecordingDemand(obligations) {
		t.Error("the pin trigger and the obligation disagree; they must be one fact")
	}
}

func containsRecordingDemand(s string) bool {
	return len(s) > 0 && slices.ContainsFunc([]string{"Record each completed item"}, func(m string) bool {
		return len(s) >= len(m) && (stringsContains(s, m))
	})
}

func stringsContains(h, n string) bool {
	for i := 0; i+len(n) <= len(h); i++ {
		if h[i:i+len(n)] == n {
			return true
		}
	}
	return false
}
