// Code organization: test file split from guards_truthfulness_test.go by responsibility (~500-line cap).
package pipeline

import (
	"testing"

	agenttools "roboticus/internal/agent/tools"
)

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
