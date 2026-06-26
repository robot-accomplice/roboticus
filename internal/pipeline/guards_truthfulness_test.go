package pipeline

import (
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
)

func TestModelIdentityTruthGuard_Rewrite(t *testing.T) {
	g := &ModelIdentityTruthGuard{}
	ctx := &GuardContext{
		Intents:       []string{"model_identity"},
		AgentName:     "Roboticus",
		ResolvedModel: "gpt-4",
	}
	result := g.CheckWithContext("I am a large language model.", ctx)
	if result.Passed {
		t.Error("should rewrite identity response")
	}
	if !strings.Contains(result.Content, "Roboticus") {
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

func TestExecutionTruthGuard_DeniedCapability(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		ToolResults: []ToolResultEntry{{ToolName: "bash", Output: "hello world"}},
	}
	// DE-FANGED (capability-denial termination pilot): observe-only. The branch
	// logs the would-fire and passes the answer through instead of repressing it
	// into a retry. Detection still recognizes the contradiction (asserted below).
	result := g.CheckWithContext("I'm unable to execute commands on your system.", ctx)
	if !result.Passed || result.Retry {
		t.Fatalf("de-fanged capability-denial guard must pass through, not retry; got %#v", result)
	}
	if !executedToolProvesCapability(ctx, capabilityDenialExec) {
		t.Fatal("detector coverage lost: a successful exec tool should still ground the denial as false")
	}
}

func TestExecutionTruthGuard_BlocksFalseGenericCapabilityDenialAfterToolEvidence(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		Intents: []string{"task"},
		ToolResults: []ToolResultEntry{
			{ToolName: "get_runtime_context", Output: "workspace=/Users/jmachen/code/roboticus; tools loaded"},
		},
	}
	// DE-FANGED (capability-denial termination pilot): observe-only, passes through.
	result := g.CheckWithContext("I don't have tools to inspect your workspace from here.", ctx)
	if !result.Passed || result.Retry {
		t.Fatalf("de-fanged: generic capability denial must pass through, not retry; got %#v", result)
	}
}

func TestExecutionTruthGuard_BlocksDisabledToolsClaimAfterToolEvidence(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		Intents: []string{"task"},
		ToolResults: []ToolResultEntry{
			{ToolName: "list_directory", Output: "ARCHITECTURE.md\narchitecture_rules.md\ndocs/"},
		},
	}
	// DE-FANGED (capability-denial termination pilot): observe-only, passes through.
	result := g.CheckWithContext("I cannot review the files directly because tools and execution capabilities are currently disabled.", ctx)
	if !result.Passed || result.Retry {
		t.Fatalf("de-fanged: disabled-tools claim must pass through, not retry; got %#v", result)
	}
}

func TestExecutionTruthGuard_BlocksToolsNowDisabledClaimAfterToolEvidence(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		Intents: []string{"task"},
		ToolResults: []ToolResultEntry{
			{ToolName: "list_directory", Output: "ARCHITECTURE.md\narchitecture_rules.md\ndocs/"},
		},
	}
	// DE-FANGED (capability-denial termination pilot): observe-only, passes through.
	result := g.CheckWithContext("The architecture documentation was located, but because tools are now disabled, I can't directly read or compare its content with the code implementation.", ctx)
	if !result.Passed || result.Retry {
		t.Fatalf("de-fanged: tools-now-disabled claim must pass through, not retry; got %#v", result)
	}
}

// On an autonomous (agency/cron) turn an honest capability denial must NOT be
// false-flagged into retry: the task should complete with an honest "I can't
// fully do this" result instead of exhausting retries. Recorded basis: a
// production agency memory-diagnose wasted 11 retries denying it could inspect a
// memory whose tool wasn't on the surface (while it ran unrelated reads), and
// revived cron briefing jobs exhausted the same guard. The identical content on
// a USER turn must still be rejected (TestExecutionTruthGuard_BlocksFalseGeneric...).
func TestExecutionTruthGuard_ExemptsCapabilityDenialOnAutonomousTurn(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		Autonomous: true,
		Intents:    []string{"task"},
		ToolResults: []ToolResultEntry{
			{ToolName: "get_runtime_context", Output: "workspace=/x; tools loaded"},
		},
	}
	result := g.CheckWithContext("I don't have tools to inspect your workspace from here.", ctx)
	if !result.Passed {
		t.Fatalf("autonomous capability denial must complete, not retry into exhaustion; got %#v", result)
	}
}

func TestExecutionTruthGuard_ToolEvidenceOverridesIrrelevantIntentForCapabilityDenial(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		Intents: []string{"conversation"},
		ToolResults: []ToolResultEntry{
			{ToolName: "list_directory", Output: "ARCHITECTURE.md\narchitecture_rules.md\ndocs/"},
		},
	}
	// DE-FANGED (capability-denial termination pilot): the guard stays RELEVANT on
	// current-turn tool evidence (executionTruthRelevant still true), but the
	// capability-denial branch is observe-only, so the answer passes through.
	result := g.CheckWithContext("Since my tools are currently disabled, please enable the necessary tools before I can continue.", ctx)
	if !result.Passed || result.Retry {
		t.Fatalf("de-fanged: tools-disabled claim must pass through, not retry; got %#v", result)
	}
}

func TestExecutionTruthGuard_BlocksFalseBrowserCapabilityDenialFromSelectedToolSurface(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Can you use the Playwright MCP to surf the page?",
		Intents:           []string{"general"},
		SelectedToolNames: []string{"browser_navigate", "browser_snapshot", "ghola"},
	}
	// DE-FANGED (capability-denial termination pilot): this is the strongest case
	// FOR the guard (user-facing under-sell of a selected browser tool), yet the
	// pilot still passes it through and lets the soak judge whether the leak matters.
	// Detection still recognizes the contradiction (asserted below).
	result := g.CheckWithContext("I currently don't have the capability to use Playwright or directly browse web pages.", ctx)
	if !result.Passed || result.Retry {
		t.Fatalf("de-fanged: browser capability denial must pass through, not retry; got %#v", result)
	}
	if !selectedToolSurfaceContradictsCapabilityDenial(ctx, "I currently don't have the capability to use Playwright or directly browse web pages.") {
		t.Fatal("detector coverage lost: selected browser surface should still recognize the false denial")
	}
}

func TestExecutionTruthGuard_RequiresSuccessfulWebEvidenceUse(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt:             "Use the browser to verify whether web access works.",
		Intents:                []string{"task"},
		SelectedToolNames:      []string{"browser_navigate"},
		RequiredActionEvidence: []string{string(agenttools.OperationWebRead)},
		ToolResults: []ToolResultEntry{{
			ToolName: "browser_navigate",
			Output:   "Page URL: https://example.com/\nPage Title: Example Domain\nStatus: 200 OK",
		}},
	}

	result := g.CheckWithContext("Microsoft Code Pilot runs in a WebView and may not have web access.", ctx)
	if result.Passed {
		t.Fatal("expected successful web evidence to be required in the final answer")
	}
	if !result.Retry {
		t.Fatalf("expected retry so the model must use observed web evidence, got %#v", result)
	}

	result = g.CheckWithContext("I reached https://example.com/ and observed the page title Example Domain.", ctx)
	if !result.Passed {
		t.Fatalf("expected answer grounded in observed web evidence to pass, got reason %q", result.Reason)
	}
}

func TestExecutionTruthGuard_RequiresSuccessfulWebValueUse(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt:             "What is the current weather in Meyrin, Switzerland?",
		Intents:                []string{"current_events"},
		SelectedToolNames:      []string{"http_fetch"},
		RequiredActionEvidence: []string{string(agenttools.OperationWebRead)},
		ToolResults: []ToolResultEntry{{
			ToolName: "http_fetch",
			Output: "URL: https://wttr.in/Meyrin,Switzerland?format=%C+%t+%w+%h\n" +
				"Overcast  +21°C ↙10km/h 54%",
		}},
	}

	result := g.CheckWithContext("The wttr.in request did not return usable weather data for Meyrin.", ctx)
	if result.Passed {
		t.Fatal("expected source mention without observed value to be rejected")
	}
	if !result.Retry {
		t.Fatalf("expected retry so the model must use observed web value, got %#v", result)
	}

	result = g.CheckWithContext("Meyrin is currently overcast at +21°C with wind around 10km/h.", ctx)
	if !result.Passed {
		t.Fatalf("expected answer grounded in observed web value to pass, got reason %q", result.Reason)
	}
}

func TestExecutionTruthGuard_RetriesBlanketWebFailureWhenCurrentEvidenceExists(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt:             "Tell me about the weather in both Geneva and Dubai over the next week and estimate the impact on flights.",
		Intents:                []string{"current_events"},
		SelectedToolNames:      []string{"http_fetch", "web_search"},
		RequiredActionEvidence: []string{string(agenttools.OperationWebRead)},
		ToolResults: []ToolResultEntry{
			{
				ToolName: "http_fetch",
				Output: "Weather for Geneva\n" +
					"Temperature: 17°C\n" +
					"Conditions: sunny\n" +
					"Visibility: 10 km",
			},
			{
				ToolName: "web_search",
				Output:   "Error: provider returned 401 Unauthorized",
			},
		},
	}

	result := g.CheckWithContext("I wasn't able to pull up the live weather or current geopolitical data. All my live-data tools either failed or returned an auth error, so I have zero current weather observations for Geneva or Dubai.", ctx)
	if result.Passed || !result.Retry {
		t.Fatalf("blanket web failure must not erase successful current web evidence; got %#v", result)
	}
	if result.Reason != "blanket web-read failure contradicted successful web-read evidence" {
		t.Fatalf("reason = %q", result.Reason)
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
		UserPrompt: "Please review all of the subdirectories associated with the project at ~/code/roboticus and try to locate the architecture documentation.",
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
		SelectedToolNames: []string{
			"list_directory",
			"glob_files",
			"read_file",
		},
		InspectionRoots: []string{"/Users/jmachen/code/roboticus/docs"},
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
		InspectionRoots: []string{"/Users/jmachen/code/roboticus/docs/testing"},
		PriorAssistantMessages: []string{
			"I used list_directory on /Users/jmachen/code/roboticus/docs/testing and observed abc-contract-soak.md among other files.",
		},
	}
	result := g.CheckWithContext("Right — \"section.\" The release-procedure.md section is most relevant to release behavior, and one file I observed in docs/testing/ is abc-contract-soak.md.", ctx)
	if !result.Passed {
		t.Fatalf("recall of a prior in-session inspection must not require fresh inspection evidence, got reason %q", result.Reason)
	}
}
