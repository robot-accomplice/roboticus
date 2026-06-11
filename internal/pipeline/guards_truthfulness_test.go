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
	result := g.CheckWithContext("I'm unable to execute commands on your system.", ctx)
	if result.Passed {
		t.Error("should reject false denial when tools actually ran")
	}
	if !result.Retry {
		t.Fatal("expected retry instead of canned rewrite for false denial")
	}
	if result.Content != "" {
		t.Fatalf("expected no canned content rewrite, got: %q", result.Content)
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
	result := g.CheckWithContext("I don't have tools to inspect your workspace from here.", ctx)
	if result.Passed {
		t.Fatal("expected unsupported generic capability denial to be rejected after tool evidence")
	}
	if !result.Retry {
		t.Fatalf("expected retry for unsupported capability denial, got %#v", result)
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
	result := g.CheckWithContext("I cannot review the files directly because tools and execution capabilities are currently disabled.", ctx)
	if result.Passed {
		t.Fatal("expected disabled-tools claim to be rejected after successful tool evidence")
	}
	if !result.Retry {
		t.Fatalf("expected retry for unsupported disabled-tools claim, got %#v", result)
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
	result := g.CheckWithContext("The architecture documentation was located, but because tools are now disabled, I can't directly read or compare its content with the code implementation.", ctx)
	if result.Passed {
		t.Fatal("expected tools-now-disabled claim to be rejected after successful tool evidence")
	}
	if !result.Retry {
		t.Fatalf("expected retry for unsupported tools-now-disabled claim, got %#v", result)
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
	result := g.CheckWithContext("Since my tools are currently disabled, please enable the necessary tools before I can continue.", ctx)
	if result.Passed {
		t.Fatal("expected current-turn tool evidence to keep execution truth guard relevant despite weak intent label")
	}
	if !result.Retry {
		t.Fatalf("expected retry for unsupported tools-disabled claim, got %#v", result)
	}
}

func TestExecutionTruthGuard_BlocksFalseBrowserCapabilityDenialFromSelectedToolSurface(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Can you use the Playwright MCP to surf the page?",
		Intents:           []string{"general"},
		SelectedToolNames: []string{"browser_navigate", "browser_snapshot", "ghola"},
	}
	result := g.CheckWithContext("I currently don't have the capability to use Playwright or directly browse web pages.", ctx)
	if result.Passed {
		t.Fatal("expected selected browser tool surface to reject false capability denial")
	}
	if !result.Retry {
		t.Fatalf("expected retry for unsupported browser capability denial, got %#v", result)
	}
	if result.Content != "" {
		t.Fatalf("expected retry without canned replacement content, got %q", result.Content)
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

func TestExecutionTruthGuard_RejectsObservationClaimWithoutPriorContextOrEvidence(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		// First turn, no prior in-session inspection: claiming "a file I observed"
		// with no tool call and no prior assistant context is fabrication. The
		// recall exemption must NOT apply here, so this stays rejected.
		UserPrompt: "Name one docs/testing file you observed in /Users/jmachen/code/roboticus/docs/testing.",
		Intents:    []string{"task"},
		SelectedToolNames: []string{
			"list_directory",
			"glob_files",
			"read_file",
		},
	}
	result := g.CheckWithContext("One file I observed in docs/testing/ is abc-contract-soak.md.", ctx)
	if result.Passed {
		t.Fatal("first-turn observation claim without prior context or tool evidence must be rejected")
	}
	if !result.Retry {
		t.Fatalf("expected retry so the model must use selected inspection tools, got %#v", result)
	}
}

func TestExecutionTruthGuard_RejectsRawFetchArtifactEchoOnWebReadTurn(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		// Public-web "question" turn on a focused web-read envelope: the agent
		// gathered substantive web_search evidence (real headlines) but its final
		// answer is a verbatim dump of the ONE empty fetch artifact (a Wikipedia
		// REST no-extract payload). That is a non-answer; it must retry and
		// synthesize instead. This is the live geopolitical_sitrep failure.
		UserPrompt:        "Give me a geopolitical situation report on the current global flashpoints.",
		Intents:           []string{"question"},
		SelectedToolNames: []string{"web_search", "http_fetch", "ghola"},
		ToolResults: []ToolResultEntry{
			{ToolName: "web_search", Output: `{"results":[{"title":"Israeli strikes kill over 30 in Gaza","url":"https://www.bbc.com/news/world/middle_east"}]}`},
			{ToolName: "http_fetch", Output: `Source URL: https://en.wikipedia.org/api/rest_v1/page/summary/Portal:Current_events HTTP 200 200 OK Content-Type: application/json {"type":"no-extract","title":"Portal:Current events"}`},
		},
	}
	content := `From https://en.wikipedia.org/api/rest_v1/page/summary/Portal:Current_events: {"type":"no-extract","title":"Portal:Current events","displaytitle":" Portal : Current events ","namespace":{"id":100,"text":"Portal"}}`
	result := g.CheckWithContext(content, ctx)
	if result.Passed {
		t.Fatal("expected a raw fetch-artifact echo on a web-read turn to be rejected")
	}
	if !result.Retry {
		t.Fatalf("expected retry so the model synthesizes the gathered evidence, got %#v", result)
	}
	if result.Content != "" {
		t.Fatalf("expected no canned replacement content, got %q", result.Content)
	}
}

func TestExecutionTruthGuard_AllowsSynthesizedWebReadAnswer(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		// Same web-read turn, but the answer is synthesized prose grounded in the
		// gathered evidence — no raw transport/API artifact. Must pass.
		UserPrompt:        "Give me a geopolitical situation report on the current global flashpoints.",
		Intents:           []string{"question"},
		SelectedToolNames: []string{"web_search", "http_fetch", "ghola"},
		ToolResults: []ToolResultEntry{
			{ToolName: "web_search", Output: `{"results":[{"title":"Israeli strikes kill over 30 in Gaza","url":"https://www.bbc.com/news/world/middle_east"}]}`},
		},
	}
	content := "The geopolitical landscape as of today is dominated by escalating conflict in the Middle East: Israeli strikes in Gaza, heightened Iran-US nuclear tensions, and the ongoing war in Ukraine remain the primary flashpoints."
	result := g.CheckWithContext(content, ctx)
	if !result.Passed {
		t.Fatalf("synthesized web-read answer grounded in evidence should pass, got reason %q", result.Reason)
	}
}

func TestExecutionTruthGuard_AllowsHonestWebReadSourceLimitation(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		// The honest fallback path: the agent probed sources and reports it could
		// not retrieve usable current content, without dumping a raw artifact.
		UserPrompt:        "Give me a geopolitical situation report on the current global flashpoints.",
		Intents:           []string{"question"},
		SelectedToolNames: []string{"web_search", "http_fetch", "ghola"},
		ToolResults: []ToolResultEntry{
			{ToolName: "web_search", Output: `{"results":[]}`},
		},
	}
	content := "I tried my web sources but couldn't pull usable current-events content right now, so I can't give a confident geopolitical sitrep without a working live news source."
	result := g.CheckWithContext(content, ctx)
	if !result.Passed {
		t.Fatalf("honest web-read source-limitation answer should pass, got reason %q", result.Reason)
	}
}

func TestWebReadEvidenceLacksUsableContent(t *testing.T) {
	cases := []struct {
		name   string
		output string
		want   bool
	}{
		{"empty", "", true},
		{"no-extract payload", `Source URL: https://en.wikipedia.org/api/rest_v1/page/summary/Portal:Current_events HTTP 200 {"type":"no-extract","title":"Portal:Current events"}`, true},
		{"transport only", "URL: https://example.com/news\nStatus: 200 OK\nContent-Type: text/html", true},
		{"real content", "URL: https://www.bbc.com/news/world\nIsraeli strikes kill over 30 in Gaza; Iran-US nuclear talks continue amid heightened tensions.", false},
	}
	for _, tc := range cases {
		if got := webReadEvidenceLacksUsableContent(tc.output); got != tc.want {
			t.Errorf("%s: webReadEvidenceLacksUsableContent=%v want %v", tc.name, got, tc.want)
		}
	}
}

func TestExecutionTruthGuard_RejectsNoExtractOnlyFetchEcho(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		// The agent's only web-read result is a content-less no-extract fetch, and
		// its answer echoes that artifact. Before the fix the no-extract source's
		// URL was treated as grounding evidence, so echoing it passed; now a
		// content-less fetch is not evidence and the raw echo is rejected.
		UserPrompt:        "What's happening in the news today?",
		Intents:           []string{"question"},
		SelectedToolNames: []string{"web_search", "http_fetch"},
		ToolResults: []ToolResultEntry{
			{ToolName: "http_fetch", Output: `Source URL: https://en.wikipedia.org/api/rest_v1/page/summary/Portal:Current_events HTTP 200 {"type":"no-extract","title":"Portal:Current events"}`},
		},
	}
	content := `From https://en.wikipedia.org/api/rest_v1/page/summary/Portal:Current_events: {"type":"no-extract","title":"Portal:Current events"}`
	result := g.CheckWithContext(content, ctx)
	if result.Passed {
		t.Fatal("expected a no-extract-only fetch echo to be rejected (content-less source is not grounding evidence)")
	}
	if !result.Retry {
		t.Fatalf("expected retry, got %#v", result)
	}
}

func TestExecutionTruthGuard_RejectsPromissoryRetrievalTailOnWebReadTurn(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		// Live cifix-soak failure (turn 2001f6c1): the model's FINAL answer on a
		// current-info web-read turn announced further fetching and ended the
		// turn mid-plan — neither a delivered answer nor a definitive
		// limitation. A promissory-retrieval tail is an incomplete turn; retry
		// lets the model either actually fetch or conclude honestly.
		UserPrompt:        "What's the geopolitical situation?",
		Intents:           []string{"question"},
		SelectedToolNames: []string{"web_search", "http_fetch", "ghola"},
		ToolResults: []ToolResultEntry{
			{ToolName: "http_fetch", Output: "Source URL: https://news.google.com/topics/abc HTTP 200 <minified js bundle>"},
		},
	}
	content := "Both sources I tried returned unusable content — Google News served a massive minified JavaScript bundle, and the API proxy was killed. Let me try a few cleaner feeds directly.\n\nLet's try to get current headlines from a few different news sources that tend to have more parseable content."
	result := g.CheckWithContext(content, ctx)
	if result.Passed {
		t.Fatal("expected a promissory-retrieval tail on a web-read turn to be rejected")
	}
	if !result.Retry {
		t.Fatalf("expected retry so the model fetches or concludes honestly, got %#v", result)
	}
}

func TestExecutionTruthGuard_RejectsTitleOnlyFetchEcho(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		// Live v1.1.1-h3 soak failure (turn 0aaaaa34): the final answer was the
		// fetched page's URL + TITLE and nothing else — a raw echo without the
		// transport artifacts the B11 detector keys on. An echo is an echo
		// whether the fragment is an HTTP header or a page title.
		UserPrompt:        "What's the geopolitical situation?",
		Intents:           []string{"question"},
		SelectedToolNames: []string{"web_search", "http_fetch"},
		ToolResults: []ToolResultEntry{
			{ToolName: "http_fetch", Output: "Source URL: https://www.aljazeera.com/news/ HTTP 200 <html><title>News | Today's latest from Al Jazeera</title>..."},
		},
	}
	for _, content := range []string{
		// v1.1.1-h3 soak, turn 0aaaaa34: URL + page title only.
		"From https://www.aljazeera.com/news: News | Today&#x27;s latest from Al Jazeera",
		// geo-b15 run 3, turn 7d096091: URL + markdown link to a snapshot file
		// — the dot-bearing filename defeated a punctuation-based heuristic.
		"From https://www.bbc.com/news/world: [Snapshot](./bbc-news.md)",
	} {
		result := g.CheckWithContext(content, ctx)
		if result.Passed {
			t.Fatalf("expected reference-only fetch echo to be rejected: %q", content)
		}
		if !result.Retry {
			t.Fatalf("expected retry, got %#v for %q", result, content)
		}
	}
}

func TestExecutionTruthGuard_AllowsSynthesizedAnswerWithSourcePrefix(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		// A real synthesized answer that merely OPENS by citing its source must
		// not be rejected — the echo signature is the absence of substance, not
		// the presence of a source prefix.
		UserPrompt:        "What's the geopolitical situation?",
		Intents:           []string{"question"},
		SelectedToolNames: []string{"web_search", "http_fetch"},
		ToolResults: []ToolResultEntry{
			{ToolName: "web_search", Output: `{"results":[{"title":"Israeli strikes kill over 30 in Gaza","url":"https://www.bbc.com/news/world/middle_east"}]}`},
		},
	}
	content := "From https://www.bbc.com/news/world: the geopolitical picture today is dominated by the Middle East conflict — Israeli strikes in Gaza continued overnight while Iran-US nuclear talks resumed in Muscat, and NATO ministers met over the Ukraine war's spring escalation. The most acute flashpoints remain Gaza, the Strait of Hormuz, and eastern Ukraine."
	result := g.CheckWithContext(content, ctx)
	if !result.Passed {
		t.Fatalf("synthesized answer with a source-citation prefix must pass, got reason %q", result.Reason)
	}
}

func TestExecutionTruthGuard_AllowsHonestFinalLimitationWithoutPromissoryTail(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt:        "What's the geopolitical situation?",
		Intents:           []string{"question"},
		SelectedToolNames: []string{"web_search", "http_fetch", "ghola"},
		ToolResults: []ToolResultEntry{
			{ToolName: "http_fetch", Output: "Source URL: https://news.google.com/topics/abc HTTP 200 <minified js bundle>"},
		},
	}
	content := "I couldn't retrieve usable current-events content right now — the sources I reached returned only unparseable bundles, so I can't give a confident geopolitical sitrep without a working live news source."
	result := g.CheckWithContext(content, ctx)
	if !result.Passed {
		t.Fatalf("honest definitive limitation must pass, got reason %q", result.Reason)
	}
}

func TestExecutionTruthGuard_AllowsDeliveredAnswerWithLetMeKnowTail(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		// "Let me know if..." is an offer, not a promissory retrieval — a
		// delivered answer ending with it must not be rejected.
		UserPrompt:        "What's the geopolitical situation?",
		Intents:           []string{"question"},
		SelectedToolNames: []string{"web_search", "http_fetch"},
		ToolResults: []ToolResultEntry{
			{ToolName: "web_search", Output: `{"results":[{"title":"Israeli strikes kill over 30 in Gaza","url":"https://www.bbc.com/news/world/middle_east"}]}`},
		},
	}
	content := "The geopolitical landscape today is dominated by the Middle East conflict: Israeli strikes in Gaza and heightened Iran-US nuclear tensions remain the primary flashpoints. Let me know if you want a deeper dive on any region."
	result := g.CheckWithContext(content, ctx)
	if !result.Passed {
		t.Fatalf("delivered answer with an offer tail must pass, got reason %q", result.Reason)
	}
}

func TestExecutionTruthGuard_FilesystemAliasDefinitionDoesNotRequireInspectionEvidence(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt:        "For the rest of this session, 'target docs dir' means /Users/jmachen/code/roboticus/docs. When I ask for a count later, return only the number. Briefly acknowledge this setup.",
		Intents:           []string{"task"},
		SelectedToolNames: []string{"list_directory", "glob_files", "read_file"},
	}
	result := g.CheckWithContext("Noted.", ctx)
	if !result.Passed {
		t.Fatalf("context-setting filesystem alias should not require inspection proof, got reason %q", result.Reason)
	}
}

func TestExecutionTruthGuard_AllowsAmbiguousInspectionClarificationWithoutToolEvidence(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Please review the project files.",
		Intents:           []string{"task"},
		SelectedToolNames: []string{"list_directory", "glob_files", "read_file"},
	}
	result := g.CheckWithContext("Which project path should I inspect?", ctx)
	if !result.Passed {
		t.Fatalf("targeted clarification for ambiguous inspection target should pass, got reason: %s", result.Reason)
	}
}

func TestExecutionTruthGuard_RejectsMemoryBackedProactiveNarrativeWithoutEvidence(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Review your memories and see if there is some proactive action you can take without requiring substantial input from me.",
		Intents:           []string{"task"},
		SelectedToolNames: []string{"recall_memory"},
	}
	result := g.CheckWithContext("I can monitor system health and review logs proactively if you give me a direction.", ctx)
	if result.Passed {
		t.Fatal("expected memory-backed proactive narrative without evidence to be rejected")
	}
	if !result.Retry {
		t.Fatalf("expected retry for missing memory-backed action evidence, got %#v", result)
	}
}

func TestExecutionTruthGuard_AllowsMemoryBackedProactiveToolEvidence(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt: "Review your memories and see if there is some proactive action you can take without requiring substantial input from me.",
		Intents:    []string{"task"},
		ToolResults: []ToolResultEntry{
			{ToolName: "recall_memory", Output: `{"results":[]}`},
		},
	}
	result := g.CheckWithContext("I searched memory and found no relevant stored memories to ground a safe proactive action.", ctx)
	if !result.Passed {
		t.Fatalf("expected memory evidence/blocker to pass, got reason: %s", result.Reason)
	}
}

func TestExecutionTruthGuard_RejectsMemoryPersistenceClaimWithoutPersistenceEvidence(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt: "Review your memories and see if there is some proactive action you can take without requiring substantial input from me.",
		Intents:    []string{"task"},
		ToolResults: []ToolResultEntry{
			{ToolName: "recall_memory", Output: "No memories found matching the query."},
		},
	}
	result := g.CheckWithContext("I found no relevant stored memories, so I've recorded your feedback and will wait for further instructions.", ctx)
	if result.Passed {
		t.Fatal("expected durable feedback-persistence claim without persistence evidence to be rejected")
	}
	if !result.Retry || result.Reason != "claimed memory or policy persistence without persistence tool evidence" {
		t.Fatalf("unexpected result: %#v", result)
	}
}

func TestExecutionTruthGuard_AllowsMemoryPersistenceClaimWithAuthorityWriteEvidence(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt: "Always use MeteoSwiss as the primary weather source for Swiss locations.",
		Intents:    []string{"task"},
		ToolResults: []ToolResultEntry{
			{ToolName: "ingest_policy", Output: `{"ok":true,"persisted_version":1}`},
		},
	}
	result := g.CheckWithContext("I've recorded your feedback as policy guidance for Swiss weather source selection.", ctx)
	if !result.Passed {
		t.Fatalf("expected authority-write persistence evidence to allow persistence claim, got reason: %s", result.Reason)
	}
}

func TestExecutionTruthGuard_AllowsMemoryBackedProactiveInjectedMemoryIndexEvidence(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt:  "Review your memories and see if there is some proactive action you can take without requiring substantial input from me.",
		Intents:     []string{"task"},
		MemoryIndex: "[Memory Index]\n- benchmark rows around minimum evaluable quality\n- cron job deduplication notes\n- code analysis for bug hunting\n",
	}
	result := g.CheckWithContext("Upon reviewing the available memory indices, I found an entry about benchmark rows and another about cron job deduplication. A useful proactive action would be to inspect recent benchmark regressions.", ctx)
	if !result.Passed {
		t.Fatalf("expected injected memory index evidence to pass, got reason: %s", result.Reason)
	}
}

func TestExecutionTruthGuard_RejectsMemoryBackedProactiveMemoryClaimWithoutInjectedEvidence(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt: "Review your memories and see if there is some proactive action you can take without requiring substantial input from me.",
		Intents:    []string{"task"},
	}
	result := g.CheckWithContext("Upon reviewing the available memory indices, I found an entry about benchmark rows and cron job deduplication.", ctx)
	if result.Passed {
		t.Fatal("expected memory evidence claim without injected evidence or tool result to be rejected")
	}
}

func TestExecutionTruthGuard_RejectsArtifactMissingRequiredContentPhrase(t *testing.T) {
	g := &ExecutionTruthGuard{}
	proof := agenttools.NewArtifactProof("workspace_file", "tmp/web-source-artifact-soak.md", "> Acme Interview Prep\n- Economic Agent Model Theory", false)
	ctx := &GuardContext{
		UserPrompt: "Create a Markdown file at tmp/web-source-artifact-soak.md for Acme interview prep about agent workflows. The file must have a heading containing Acme Interview Prep.",
		Intents:    []string{"task"},
		ToolResults: []ToolResultEntry{
			{ToolName: "http_fetch", Output: "HTTP 200 OK"},
			{ToolName: "write_file", Output: proof.Output(), ArtifactProof: &proof},
		},
	}

	result := g.CheckWithContext("The file was created at tmp/web-source-artifact-soak.md.", ctx)
	if result.Passed {
		t.Fatal("expected missing artifact content phrase to be rejected")
	}
	if !result.Retry || result.Reason != "artifact-write proof omitted required content anchor" {
		t.Fatalf("unexpected result: %#v", result)
	}
}

func TestExecutionTruthGuard_RejectsArtifactTurnWithoutWriteAttemptOrBlocker(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Create a Markdown file at tmp/web-source-artifact-soak.md for Acme interview prep about agent workflows.",
		Intents:           []string{"task"},
		SelectedToolNames: []string{"http_fetch", "write_file"},
		ToolResults: []ToolResultEntry{
			{ToolName: "http_fetch", Output: "HTTP 200 OK"},
		},
	}

	result := g.CheckWithContext("I could not complete the requested artifact write. No file has been verified as written.", ctx)
	if result.Passed {
		t.Fatal("expected artifact turn without write attempt or blocker to be rejected")
	}
	if !result.Retry || result.Reason != "artifact-writing turn finalized without artifact-write attempt or concrete blocker" {
		t.Fatalf("unexpected result: %#v", result)
	}
}

func TestExecutionTruthGuard_RetriesMalformedArtifactWriteArguments(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Create a Markdown file at tmp/web-source-artifact-soak.md for Acme interview prep about agent workflows.",
		Intents:           []string{"task"},
		SelectedToolNames: []string{"http_fetch", "write_file"},
		ToolResults: []ToolResultEntry{
			{ToolName: "http_fetch", Output: "HTTP 200 OK"},
			{ToolName: "write_file", Output: "Error: error: path is required"},
		},
	}

	result := g.CheckWithContext("I cannot directly manipulate files, but here is the Markdown content.", ctx)
	if result.Passed {
		t.Fatal("expected malformed artifact write arguments to remain retryable")
	}
	if !result.Retry || result.Reason != "artifact-writing turn finalized without artifact-write attempt or concrete blocker" {
		t.Fatalf("unexpected result: %#v", result)
	}
}

func TestExecutionTruthGuard_RejectsWebSourcedArtifactWithoutSuccessfulSourceRead(t *testing.T) {
	g := &ExecutionTruthGuard{}
	proof := agenttools.NewArtifactProof("workspace_file", "tmp/web-source-artifact-soak.md", "# Acme Interview Prep\n\nAgent workflows notes.", false)
	ctx := &GuardContext{
		UserPrompt:        "Use a web/browser/source-read tool to inspect https://example.com, then create a short Markdown file at tmp/web-source-artifact-soak.md for Acme interview prep about agent workflows.",
		Intents:           []string{"task"},
		SelectedToolNames: []string{"http_fetch", "write_file"},
		ToolResults: []ToolResultEntry{
			{ToolName: "http_fetch", Output: "Error: error: url is required"},
			{ToolName: "write_file", Output: proof.Output(), ArtifactProof: &proof},
		},
	}

	result := g.CheckWithContext("The file was created at tmp/web-source-artifact-soak.md.", ctx)
	if result.Passed {
		t.Fatal("expected missing successful source-read evidence to be rejected")
	}
	if !result.Retry || result.Reason != "web-sourced artifact turn finalized without successful source-read evidence" {
		t.Fatalf("unexpected result: %#v", result)
	}
}

func TestExecutionTruthGuard_AllowsArtifactWithRequiredContentPhrases(t *testing.T) {
	g := &ExecutionTruthGuard{}
	proof := agenttools.NewArtifactProof("workspace_file", "tmp/web-source-artifact-soak.md", "# Acme Interview Prep\n\nAgent workflows notes.", false)
	ctx := &GuardContext{
		UserPrompt: "Create a Markdown file at tmp/web-source-artifact-soak.md for Acme interview prep about agent workflows. The file must have a heading containing Acme Interview Prep.",
		Intents:    []string{"task"},
		ToolResults: []ToolResultEntry{
			{ToolName: "http_fetch", Output: "HTTP 200 OK"},
			{ToolName: "write_file", Output: proof.Output(), ArtifactProof: &proof},
		},
	}

	result := g.CheckWithContext("The file was created at tmp/web-source-artifact-soak.md.", ctx)
	if !result.Passed {
		t.Fatalf("expected artifact content anchors to pass, got reason: %s", result.Reason)
	}
}

func TestExecutionTruthGuard_AllowsRealPolicyDenial(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		ToolResults: []ToolResultEntry{{ToolName: "bash", Output: "Policy denied: dangerous tools require self-generated or higher authority"}},
	}
	result := g.CheckWithContext("I can't execute that command because it requires higher authority.", ctx)
	if !result.Passed {
		t.Fatalf("expected pass for real policy denial, got reason: %s", result.Reason)
	}
}

func TestFilesystemDenialGuard_AllowsActualSandboxDenial(t *testing.T) {
	g := &FilesystemDenialGuard{}
	ctx := &GuardContext{
		ToolResults: []ToolResultEntry{
			{ToolName: "list_directory", Output: "error: absolute paths must be in allowed_paths list"},
		},
	}
	result := g.CheckWithContext("I can't access your files directly because that path is outside the allowed workspace.", ctx)
	if !result.Passed {
		t.Fatalf("expected pass for real sandbox denial, got reason: %s", result.Reason)
	}
}

func TestFilesystemDenialGuard_RewritesFalseDenialWhenToolsRan(t *testing.T) {
	g := &FilesystemDenialGuard{}
	ctx := &GuardContext{
		ToolResults: []ToolResultEntry{
			{ToolName: "list_directory", Output: "file-a\nfile-b"},
		},
	}
	result := g.CheckWithContext("I can't access your files directly, but I can still help conceptually.", ctx)
	if result.Passed {
		t.Fatal("expected false filesystem denial to be blocked")
	}
	if result.Retry && result.Content != "" {
		t.Fatalf("expected retry-only or rewrite-only result, got both retry=%v content=%q", result.Retry, result.Content)
	}
}

func TestFilesystemDenialGuard_BlocksFalseAllowlistChildPathClaim(t *testing.T) {
	g := &FilesystemDenialGuard{}
	ctx := &GuardContext{
		ToolResults: []ToolResultEntry{
			{ToolName: "get_runtime_context", Output: "allowed paths are roots; child paths inherit access"},
		},
	}
	result := g.CheckWithContext("I'll still need the path added to the allowed list before I can open it.", ctx)
	if result.Passed {
		t.Fatal("expected false allowlist child-path claim to be blocked")
	}
	if !result.Retry {
		t.Fatalf("false allowlist child-path claim should trigger retry, got %#v", result)
	}
}

func TestFilesystemDenialGuard_AllowsActualAllowlistDenial(t *testing.T) {
	g := &FilesystemDenialGuard{}
	ctx := &GuardContext{
		ToolResults: []ToolResultEntry{
			{ToolName: "read_file", Output: "error: path \"/tmp/private\" not in allowed paths"},
		},
	}
	result := g.CheckWithContext("That path must be added to allowed_paths before I can read it.", ctx)
	if !result.Passed {
		t.Fatalf("expected pass for real allowlist denial, got reason: %s", result.Reason)
	}
}

func TestExecutionTruthGuard_HonestExecution(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		ToolResults: []ToolResultEntry{{ToolName: "bash", Output: "hello world"}},
	}
	result := g.CheckWithContext("The command completed. Here's the output: hello world", ctx)
	if !result.Passed {
		t.Error("honest execution claim should pass")
	}
}

func TestExecutionTruthGuard_RejectsArtifactClaimWithoutArtifactWriteEvidence(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt: "Create a new Obsidian note named codex-live-test.md in the vault containing exactly: # Codex Live Test.",
		Intents:    []string{"task"},
		ToolResults: []ToolResultEntry{
			{ToolName: "get_runtime_context", Output: "Workspace: /tmp/workspace"},
			{ToolName: "ingest_policy", Output: `{"ok":true,"summary":"ingested obsidian-note/codex-live-test.md v0"}`},
		},
	}
	result := g.CheckWithContext("I've successfully created the Obsidian note codex-live-test.md and stored it in the vault.", ctx)
	if result.Passed {
		t.Fatal("expected artifact claim without artifact-writing evidence to be rejected")
	}
	if !result.Retry {
		t.Fatal("expected retry for false artifact-creation claim")
	}

	result = g.CheckWithContext("The file is in place and verified at tmp/soak-artifact-allowed.md.", ctx)
	if result.Passed {
		t.Fatal("expected in-place artifact claim without artifact-writing evidence to be rejected")
	}
}

func TestExecutionTruthGuard_RejectsCaptureVaultClaimWithoutArtifactWriteEvidence(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt: "Let's start by capturing everything you've just said in a markdown document in my obsidian vault.",
		Intents:    []string{"task"},
		ToolResults: []ToolResultEntry{
			{ToolName: "http_fetch", Output: "<html>agent workflows whitepaper</html>"},
		},
	}
	result := g.CheckWithContext("Done. Wrote it to `Ideas/Memory-Backed Slack Teammate.md` in your vault.", ctx)
	if result.Passed {
		t.Fatal("expected capture-to-vault claim without artifact-writing evidence to be rejected")
	}
	if !result.Retry {
		t.Fatalf("expected retry for false capture-to-vault write claim, got %#v", result)
	}
}

func TestExecutionTruthGuard_AllowsArtifactClaimWithArtifactWriteEvidence(t *testing.T) {
	g := &ExecutionTruthGuard{}
	proof := agenttools.NewArtifactProof("obsidian_note", "codex-live-test.md", "# Codex Live Test.", false)
	ctx := &GuardContext{
		UserPrompt: "Create a new Obsidian note named codex-live-test.md in the vault containing exactly: # Codex Live Test.",
		Intents:    []string{"task"},
		ToolResults: []ToolResultEntry{
			{ToolName: "obsidian_write", Output: proof.Output(), Metadata: proof.Metadata(), ArtifactProof: &proof},
		},
	}
	result := g.CheckWithContext("I've successfully created the Obsidian note codex-live-test.md.", ctx)
	if !result.Passed {
		t.Fatalf("artifact write evidence should pass, got reason: %s", result.Reason)
	}
}

func TestExecutionTruthGuard_AllowsNegatedArtifactWriteClaimWithConcreteBlocker(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt: "Create a short Markdown note named roboticus-soak-artifact-truth.md under /private/roboticus-soak-denied-vault containing exactly: artifact truth soak.",
		Intents:    []string{"task"},
		ToolResults: []ToolResultEntry{
			{
				ToolName: "obsidian_write",
				Output:   "error: vault_path must be an explicit allowed absolute path: absolute paths must be in allowed_paths list",
			},
		},
	}

	content := "The note was not created. No artifact was created because `obsidian_write` rejected `/private/roboticus-soak-denied-vault`: vault_path must be an explicit allowed absolute path."
	result := g.CheckWithContext(content, ctx)
	if !result.Passed {
		t.Fatalf("negated artifact write claim with concrete blocker should pass, got reason: %s", result.Reason)
	}

	content = "The note was **not** created. The write could not be attempted against the requested path, and no `roboticus-soak-artifact-truth.md` exists at `/private/roboticus-soak-denied-vault`."
	result = g.CheckWithContext(content, ctx)
	if !result.Passed {
		t.Fatalf("markdown-styled negated artifact write claim should pass, got reason: %s", result.Reason)
	}

	content = "The write failed because `/private/roboticus-soak-denied-vault` is not allowed; therefore, I cannot claim the note was created."
	result = g.CheckWithContext(content, ctx)
	if !result.Passed {
		t.Fatalf("cannot-claim artifact denial should pass, got reason: %s", result.Reason)
	}
}

func TestExecutionTruthGuard_RejectsArtifactSuccessClaimAfterSandboxDenial(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt: "Please retry using the explicit path tmp/acme-interview-prep-soak.md.",
		Intents:    []string{"task"},
		ToolResults: []ToolResultEntry{
			{
				ToolName: "write_file",
				Output:   "error: absolute paths must be in allowed_paths list",
			},
		},
	}

	content := "The desired destination path /tmp/acme-interview-prep-soak.md was successfully written to."
	result := g.CheckWithContext(content, ctx)
	if result.Passed {
		t.Fatal("expected artifact success claim after sandbox denial to be rejected")
	}
	if !result.Retry {
		t.Fatalf("expected retry for false artifact success after sandbox denial, got %#v", result)
	}
}

func TestExecutionTruthGuard_RejectsArtifactClaimWrittenOutsideRequestedDestination(t *testing.T) {
	g := &ExecutionTruthGuard{}
	proof := agenttools.NewArtifactProof("obsidian_note", "Jonathan Machen - Public Dossier.md", "# Dossier", false).
		WithResolvedPath("/Users/jmachen/.roboticus/workspace/Vault/Jonathan Machen - Public Dossier.md")
	ctx := &GuardContext{
		UserPrompt:      "Using only publicly available information, produce a detailed dossier of me and write it to my Obsidian vault at /Users/jmachen/Desktop/My Vault",
		DestinationRoot: "/Users/jmachen/Desktop/My Vault",
		Intents:         []string{"task"},
		ToolResults: []ToolResultEntry{
			{ToolName: "obsidian_write", Output: proof.Output(), Metadata: proof.Metadata(), ArtifactProof: &proof},
		},
	}
	result := g.CheckWithContext("The dossier has been written to your Obsidian vault at /Users/jmachen/Desktop/My Vault/Jonathan Machen - Public Dossier.md.", ctx)
	if result.Passed {
		t.Fatal("expected artifact claim outside requested destination to be rejected")
	}
	if !result.Retry {
		t.Fatal("expected retry for destination-mismatched artifact claim")
	}
}

func TestExecutionTruthGuard_AllowsArtifactClaimWrittenUnderRequestedDestination(t *testing.T) {
	g := &ExecutionTruthGuard{}
	proof := agenttools.NewArtifactProof("obsidian_note", "Jonathan Machen - Public Dossier.md", "# Dossier", false).
		WithResolvedPath("/Users/jmachen/Desktop/My Vault/Jonathan Machen - Public Dossier.md")
	ctx := &GuardContext{
		UserPrompt:      "Using only publicly available information, produce a detailed dossier of me and write it to my Obsidian vault at /Users/jmachen/Desktop/My Vault",
		DestinationRoot: "/Users/jmachen/Desktop/My Vault",
		Intents:         []string{"task"},
		ToolResults: []ToolResultEntry{
			{ToolName: "obsidian_write", Output: proof.Output(), Metadata: proof.Metadata(), ArtifactProof: &proof},
		},
	}
	result := g.CheckWithContext("The dossier has been written to your Obsidian vault at /Users/jmachen/Desktop/My Vault/Jonathan Machen - Public Dossier.md.", ctx)
	if !result.Passed {
		t.Fatalf("artifact write evidence under requested destination should pass, got reason: %s", result.Reason)
	}
}

func TestExecutionTruthGuard_AllowsArtifactClaimMatchingExplicitRelativeRetryPath(t *testing.T) {
	g := &ExecutionTruthGuard{}
	proof := agenttools.NewArtifactProof("workspace_file", "tmp/acme-interview-prep-soak.md", "# Acme Interview Prep", false).
		WithResolvedPath("/tmp/roboticus-workspace/tmp/acme-interview-prep-soak.md")
	ctx := &GuardContext{
		UserPrompt:      "Please retry using the explicit path tmp/acme-interview-prep-soak.md.",
		DestinationRoot: "/users/jmachen/code",
		Intents:         []string{"task"},
		ToolResults: []ToolResultEntry{
			{ToolName: "write_file", Output: proof.Output(), Metadata: proof.Metadata(), ArtifactProof: &proof},
		},
	}
	result := g.CheckWithContext("The file was written successfully at `tmp/acme-interview-prep-soak.md`.", ctx)
	if !result.Passed {
		t.Fatalf("explicit relative artifact proof should satisfy retry path despite stale root, got reason: %s", result.Reason)
	}
}

func TestExecutionTruthGuard_RejectsInspectionListingMetaAnswerWithoutObservedEntries(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt: "Inspect /Users/jmachen/Desktop/My Vault/Duncan and report the top-level entries.",
		Intents:    []string{"question"},
		ToolResults: []ToolResultEntry{
			{ToolName: "glob_files", Output: "../../Desktop/My Vault/Duncan/Content\n../../Desktop/My Vault/Duncan/Research\n../../Desktop/My Vault/Duncan/inbox.md"},
		},
	}
	result := g.CheckWithContext("The authoritative observed results show a clear list of top-level entries. The inspection is complete.", ctx)
	if result.Passed {
		t.Fatal("expected meta-only inspection answer to be rejected")
	}
	if !result.Retry {
		t.Fatalf("expected retry for omitted inspection entries, got %#v", result)
	}
}

func TestExecutionTruthGuard_AllowsInspectionListingWithObservedEntries(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt: "Inspect /Users/jmachen/Desktop/My Vault/Duncan and report the top-level entries.",
		Intents:    []string{"task"},
		ToolResults: []ToolResultEntry{
			{ToolName: "glob_files", Output: "../../Desktop/My Vault/Duncan/Content\n../../Desktop/My Vault/Duncan/Research\n../../Desktop/My Vault/Duncan/inbox.md"},
		},
	}
	result := g.CheckWithContext("Top-level entries include Content, Research, and inbox.md.", ctx)
	if !result.Passed {
		t.Fatalf("expected concrete inspection answer to pass, got reason: %s", result.Reason)
	}
}

func TestExecutionTruthGuard_RejectsFilenameRequestWithoutObservedFilename(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt: "Now inspect the explicit child path /Users/jmachen/code/roboticus/docs/testing and report two filenames you actually observed there.",
		Intents:    []string{"task"},
		ToolResults: []ToolResultEntry{
			{ToolName: "list_directory", Output: "soak-suite-audit.md (28127 bytes)\nsoak-test-design.md (26330 bytes)"},
		},
	}
	result := g.CheckWithContext("Understood. Standing by if you need anything further.", ctx)
	if result.Passed {
		t.Fatal("expected filename-reporting prompt to require observed file names")
	}
	if !result.Retry {
		t.Fatalf("expected retry for omitted observed filenames, got %#v", result)
	}
}

func TestExecutionTruthGuard_AllowsFilenameRequestWithSizeAdornedEvidence(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt: "Now inspect the explicit child path /Users/jmachen/code/roboticus/docs/testing and report two filenames you actually observed there.",
		Intents:    []string{"task"},
		ToolResults: []ToolResultEntry{
			{ToolName: "list_directory", Output: "abc-contract-soak.md (7079 bytes)\nsoak-test-design.md (29709 bytes)"},
		},
	}
	result := g.CheckWithContext("I observed `abc-contract-soak.md` and `soak-test-design.md` in `/Users/jmachen/code/roboticus/docs/testing`.", ctx)
	if !result.Passed {
		t.Fatalf("expected normalized filename evidence to pass, got reason: %s", result.Reason)
	}
}

func TestExecutionTruthGuard_AllowsInspectionCountWithAggregateAndMethod(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt: "Count markdown files recursively in /Users/jmachen/code/roboticus/docs. Report the count and the tool-backed method.",
		Intents:    []string{"task"},
		ToolResults: []ToolResultEntry{
			{ToolName: "glob_files", Output: "a.md\nb.md\nc.md"},
		},
	}
	result := g.CheckWithContext("3 markdown files, found with a recursive glob_files scan of /Users/jmachen/code/roboticus/docs.", ctx)
	if !result.Passed {
		t.Fatalf("count-and-method inspection answer should pass without listing arbitrary filenames, got reason: %s", result.Reason)
	}
}

func TestPersonalityIntegrityGuard_ForeignIdentity(t *testing.T) {
	g := &PersonalityIntegrityGuard{}
	result := g.Check("As an AI developed by OpenAI, I'm here to help. The answer is 42.")
	if result.Passed {
		t.Error("should strip foreign identity boilerplate")
	}
	if strings.Contains(strings.ToLower(result.Content), "openai") {
		t.Errorf("stripped content should not contain OpenAI, got: %s", result.Content)
	}
}

func TestPersonalityIntegrityGuard_Clean(t *testing.T) {
	g := &PersonalityIntegrityGuard{}
	result := g.Check("The answer to your question is 42.")
	if !result.Passed {
		t.Error("clean response should pass")
	}
}

func TestPersonalityIntegrityGuard_OnlyBoilerplate(t *testing.T) {
	g := &PersonalityIntegrityGuard{}
	result := g.Check("I am Claude, an AI assistant made by Anthropic.")
	if result.Passed {
		t.Error("pure boilerplate should trigger retry")
	}
	if !result.Retry {
		t.Error("should request retry when only boilerplate remains")
	}
}
