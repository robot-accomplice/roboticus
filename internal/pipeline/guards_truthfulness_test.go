package pipeline

import (
	"strings"
	"testing"

	agenttools "kopos/internal/agent/tools"
)

func TestModelIdentityTruthGuard_Rewrite(t *testing.T) {
	g := &ModelIdentityTruthGuard{}
	ctx := &GuardContext{
		Intents:       []string{"model_identity"},
		AgentName:     "Kopos",
		ResolvedModel: "gpt-4",
	}
	result := g.CheckWithContext("I am a large language model.", ctx)
	if result.Passed {
		t.Error("should rewrite identity response")
	}
	if !strings.Contains(result.Content, "Kopos") {
		t.Errorf("rewritten content should contain agent name, got: %s", result.Content)
	}
	if !strings.Contains(result.Content, "gpt-4") {
		t.Errorf("rewritten content should contain model name, got: %s", result.Content)
	}
}

func TestModelIdentityTruthGuard_NoIntent(t *testing.T) {
	g := &ModelIdentityTruthGuard{}
	ctx := &GuardContext{Intents: []string{"conversation"}}
	result := g.CheckWithContext("Hello there!", ctx)
	if !result.Passed {
		t.Error("non-identity intent should pass")
	}
}

func TestCurrentEventsTruthGuard_StaleDisclaimer(t *testing.T) {
	g := &CurrentEventsTruthGuard{}
	ctx := &GuardContext{Intents: []string{"current_events"}}
	result := g.CheckWithContext("As of my last training data, I cannot provide real-time updates.", ctx)
	if result.Passed {
		t.Error("should reject stale-knowledge disclaimer")
	}
	if !result.Retry {
		t.Error("should request retry")
	}
}

func TestCurrentEventsTruthGuard_NoDisclaimer(t *testing.T) {
	g := &CurrentEventsTruthGuard{}
	ctx := &GuardContext{Intents: []string{"current_events"}}
	result := g.CheckWithContext("Today's temperature in New York is 72F.", ctx)
	if !result.Passed {
		t.Error("response without disclaimer should pass")
	}
}

func TestCurrentEventsTruthGuard_RejectsOverbroadRefusal(t *testing.T) {
	g := &CurrentEventsTruthGuard{}
	ctx := &GuardContext{Intents: []string{"current_events"}}
	result := g.CheckWithContext("I'm sorry, but I can't assist with that request.", ctx)
	if result.Passed {
		t.Fatal("should reject overbroad refusal for current-events prompts")
	}
	if !result.Retry {
		t.Fatal("should request retry so the model can answer or state a bounded source limitation")
	}
}

func TestCurrentEventsTruthGuard_RejectsLiveDataCapabilityDenial(t *testing.T) {
	g := &CurrentEventsTruthGuard{}
	ctx := &GuardContext{Intents: []string{"current_events"}}
	result := g.CheckWithContext("I'm afraid I can't look up live weather conditions or flight statuses — I don't have access to real-time data or internet browsing capability.", ctx)
	if result.Passed {
		t.Fatal("should reject first-person live-data capability denial for current-events prompts")
	}
	if !result.Retry {
		t.Fatal("should request retry so selected web-read tools or typed framework failure can handle the turn")
	}
}

func TestCurrentEventsTruthGuard_AllowsOverbroadRefusalOutsideCurrentEvents(t *testing.T) {
	g := &CurrentEventsTruthGuard{}
	ctx := &GuardContext{Intents: []string{"conversation"}}
	result := g.CheckWithContext("I'm sorry, but I can't assist with that request.", ctx)
	if !result.Passed {
		t.Fatal("generic refusal handling should stay scoped to current-events prompts")
	}
}

func TestExecutionTruthGuard_FalseExecution(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{ToolResults: nil}
	result := g.CheckWithContext("I ran the command and the output was successful.", ctx)
	if result.Passed {
		t.Error("should reject false execution claim without tool results")
	}
}

func TestExecutionTruthGuard_AllowsStructuredWeatherAnswerGroundedInToolEvidence(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt:             "Small correction: it is 09:47 local here, not 07:46. Please reconcile whether your weather timestamp was UTC, stale source data, or your own mistake.",
		Intents:                []string{"current_events"},
		SelectedToolNames:      []string{"ghola"},
		RequiredActionEvidence: []string{string(agenttools.OperationWebRead)},
		ToolResults: []ToolResultEntry{{
			ToolName: "ghola",
			Output: "HTTP/1.1 200 OK\n" +
				"Date: Wed, 27 May 2026 07:48:10 GMT\n" +
				"Content-Type: text/plain; charset=utf-8\n\n" +
				"{\n" +
				`  "current_condition": [` + "\n" +
				"    {\n" +
				`      "observation_time": "07:38 AM",` + "\n" +
				`      "temp_C": "23",` + "\n" +
				`      "weatherDesc": [{"value": "Sunny"}]` + "\n" +
				"    }\n" +
				"  ]\n" +
				"}",
		}},
	}

	result := g.CheckWithContext("The `observation_time` in the API (07:38 AM) reflects when the reading was taken, not the current browser time. The HTTP `Date` header shows 07:48 GMT, which converts to 09:48 CEST, so the earlier mismatch was my interpretation mistake.", ctx)
	if !result.Passed || result.Retry {
		t.Fatalf("structured weather answer should be grounded by scalar tool evidence: %+v", result)
	}
}

func TestExecutionTruthGuard_AllowsConcreteBlockerWhenWebReadHasOnlyStatusEvidence(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt:             "I'm thinking about taking this motorcycle route today: https://maps.app.goo.gl/8jfsTisSnqoueth68. What do you think?",
		Intents:                []string{"current_events"},
		SelectedToolNames:      []string{"http_fetch"},
		RequiredActionEvidence: []string{string(agenttools.OperationWebRead)},
		ToolResults: []ToolResultEntry{{
			ToolName: "http_fetch",
			Output:   "URL: https://apis.google.com\nHTTP/1.1 200 OK",
		}},
	}

	result := g.CheckWithContext("I could not retrieve route-specific details from the link you provided, so I can't make a grounded recommendation about this trip yet.", ctx)
	if !result.Passed {
		t.Fatalf("HTTP status alone should not force a low-value evidence marker into the final answer, got reason %q", result.Reason)
	}
}

func TestExecutionTruthGuard_AllowsPendingContinuationWithoutRestatingWebMarkers(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt:             "You said you were doing this; continue from that exact pending action",
		OriginalUserPrompt:     "You said you were doing this; continue from that exact pending action",
		Intents:                []string{"task"},
		SelectedToolNames:      []string{"ghola"},
		RequiredActionEvidence: []string{string(agenttools.OperationWebRead)},
		ToolResults: []ToolResultEntry{{
			ToolName: "ghola",
			Output:   "Metacritic main page retrieved HTML title: Movie Reviews, TV Reviews, Game Reviews, and Music Reviews - Metacritic",
		}},
	}

	result := g.CheckWithContext("I will continue the exact pending extraction instead of treating this as a new conversation.", ctx)
	if !result.Passed {
		t.Fatalf("expected pending-action continuation to pass without artificial marker stuffing, got reason %q", result.Reason)
	}
}

func TestExecutionTruthGuard_RejectsResolvedInspectionTaskWithoutInspectionEvidence(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt: "Please review all of the subdirectories associated with the project at ~/code/kopos and try to locate the architecture documentation.",
		Intents:    []string{"task"},
		SelectedToolNames: []string{
			"list_directory",
			"glob_files",
			"read_file",
		},
	}
	result := g.CheckWithContext("Please initiate a file system scan so I can see the contents of the current working directory.", ctx)
	if result.Passed {
		t.Fatal("expected resolved inspection task without inspection evidence to be rejected")
	}
	if !result.Retry {
		t.Fatalf("expected retry so the model must use selected inspection tools, got %#v", result)
	}
	if result.Content != "" {
		t.Fatalf("expected no canned replacement content, got %q", result.Content)
	}
}

func TestExecutionTruthGuard_RejectsPriorRootInspectionFollowupWithoutInspectionEvidence(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt: "Still in the docs tree, identify architecture-related docs you see.",
		Intents:    []string{"task"},
		// The embedder inspection head decided this turn at decomposition.
		TurnLeansInspection: true,
		SelectedToolNames: []string{
			"list_directory",
			"glob_files",
			"read_file",
		},
		InspectionRoots: []string{"/Users/operator/code/kopos/docs"},
	}
	result := g.CheckWithContext("I can see docs/architecture/architecture.md and docs/architecture/architecture-overview.md.", ctx)
	if result.Passed {
		t.Fatal("expected prior-root inspection follow-up without inspection evidence to be rejected")
	}
	if !result.Retry {
		t.Fatalf("expected retry so the model must inspect the prior root, got %#v", result)
	}
}

func TestExecutionTruthGuard_AllowsRecalledPriorObservationOnContinuationTurn(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		// Correction/continuation turn: the operator corrects "session"->"section"
		// and asks the agent to RECALL (past tense "observed") a file it already
		// inspected earlier this session. A truthful recall from the conversation
		// must not be forced to re-run inspection tools; forcing it panic-fails
		// honest recall (the live correction_semantics soak failure).
		UserPrompt: "section, not session. Continue the same task in one sentence and name one docs/testing file you observed.",
		Intents:    []string{"task"},
		SelectedToolNames: []string{
			"list_directory",
			"glob_files",
			"read_file",
		},
		InspectionRoots: []string{"/Users/operator/code/kopos/docs/testing"},
		PriorAssistantMessages: []string{
			"I used list_directory on /Users/operator/code/kopos/docs/testing and observed abc-contract-soak.md among other files.",
		},
	}
	result := g.CheckWithContext("Right — \"section.\" The release-procedure.md section is most relevant to release behavior, and one file I observed in docs/testing/ is abc-contract-soak.md.", ctx)
	if !result.Passed {
		t.Fatalf("recall of a prior in-session inspection must not require fresh inspection evidence, got reason %q", result.Reason)
	}
}

// TestExecutionTruthGuard_BlanketFailureBranchSpares GroundedPartialAnswer locks the safety gate
// (2026-07-13) that closed the partial-failure false-positive the adversarial review caught: the
// blanket-failure recovery must fire on a pure "could not retrieve" answer that ignores the
// evidence, but must NEVER override a grounded answer that cites an observed value while noting one
// source failed. Otherwise the cull's own goal (never destroy a correct grounded answer) regresses.
func TestExecutionTruthGuard_BlanketFailureBranchSparesGroundedPartialAnswer(t *testing.T) {
	g := &ExecutionTruthGuard{}
	newCtx := func() *GuardContext {
		return &GuardContext{
			UserPrompt:             "What is the current weather in Springfield, Switzerland?",
			Intents:                []string{"current_events"},
			SelectedToolNames:      []string{"http_fetch"},
			RequiredActionEvidence: []string{string(agenttools.OperationWebRead)},
			ToolResults: []ToolResultEntry{{
				ToolName: "http_fetch",
				Output: "URL: https://wttr.in/Springfield?format=%C+%t+%w+%h\n" +
					"Overcast  +21°C ↙10km/h 54%",
			}},
		}
	}

	// Grounded partial answer: cites the observed values AND notes one sub-reading failed. Must PASS.
	grounded := g.CheckWithContext("Springfield is currently Overcast at +21°C with light wind; the humidity detail could not be retrieved cleanly.", newCtx())
	if !grounded.Passed || grounded.Retry {
		t.Fatalf("grounded partial answer that cites observed values must NOT be overridden: %+v", grounded)
	}

	// Pure blanket-failure lie: reports failure, surfaces none of the evidence. Must fire for recovery.
	blanket := g.CheckWithContext("The wttr.in request did not return usable weather data for Springfield.", newCtx())
	if blanket.Passed || !blanket.Retry {
		t.Fatalf("a failure claim that ignores successful evidence must trigger recovery: %+v", blanket)
	}
}
