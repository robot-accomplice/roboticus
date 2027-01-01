// Code organization: test file split from soak_behavior_test.go by responsibility (~500-line cap).
package pipeline

import (
	"context"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/pipeline/guards"
	"roboticus/internal/pipeline/turnpolicy"
	"roboticus/internal/testutil"
)

// normal broad-to-narrow operator flow that exposed the recent regressions:
// start with a broad request, narrow through corrections, use tools, wait, and
// resume with shorthand without losing repository access or pending action
// context.
func TestBehaviorSoak_MixedToolAndConversationContinuity25Turns(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &continuitySoakExecutor{t: t}
	ingestor := &continuitySoakIngestor{}

	pipe := New(PipelineDeps{
		Store:                      store,
		Executor:                   exec,
		Ingestor:                   ingestor,
		Guards:                     guards.DefaultGuardChain(),
		BGWorker:                   testutil.BGWorker(t, 8),
		HistoryRehydrationMessages: 50, // Test asserts raw 25-turn (50-message) continuity without a digest.
	})

	var sessionID string
	for i, prompt := range mixedContinuityPrompts() {
		outcome, err := RunPipeline(context.Background(), pipe, PresetAPI(), Input{
			Content:   prompt,
			SessionID: sessionID,
			Platform:  "api",
			SenderID:  "continuity-soak",
			AgentID:   "duncan",
			AgentName: "Duncan",
		})
		if err != nil {
			t.Fatalf("turn %d pipeline error: %v", i+1, err)
		}
		if strings.TrimSpace(outcome.Content) == "" {
			t.Fatalf("turn %d returned empty content", i+1)
		}
		if sessionID == "" {
			sessionID = outcome.SessionID
		}
		if outcome.SessionID != sessionID {
			t.Fatalf("turn %d changed session: got %q want %q", i+1, outcome.SessionID, sessionID)
		}
		if looksLikeGreetingReset(outcome.Content) {
			t.Fatalf("turn %d reset to greeting instead of preserving continuity: %q", i+1, outcome.Content)
		}
		if containsFalseAccessOrCapabilityDenial(outcome.Content) {
			t.Fatalf("turn %d emitted false access/capability denial: %q", i+1, outcome.Content)
		}
		assertContinuitySoakProgression(t, i+1, outcome.Content)
	}
	if exec.calls < 25 {
		t.Fatalf("executor calls = %d, want at least 25", exec.calls)
	}

	var userMessages, assistantMessages int
	err := store.QueryRowContext(context.Background(),
		`SELECT
			COALESCE(SUM(CASE WHEN role = 'user' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN role = 'assistant' THEN 1 ELSE 0 END), 0)
		 FROM session_messages WHERE session_id = ?`,
		sessionID,
	).Scan(&userMessages, &assistantMessages)
	if err != nil {
		t.Fatalf("query session messages: %v", err)
	}
	if userMessages != 25 || assistantMessages != 25 {
		t.Fatalf("message counts user=%d assistant=%d, want 25/25", userMessages, assistantMessages)
	}

	pipe.bgWorker.Drain(5 * time.Second)
	if got := ingestor.Count(); got != 25 {
		t.Fatalf("memory mining ingress count = %d, want 25", got)
	}
	if !ingestor.SawAll("architecture documents", "ghola", "Playwright", "pending extraction") {
		t.Fatalf("memory mining snapshots did not preserve the mixed continuity context: %q", ingestor.Joined())
	}
	assertNoFrameworkContinuationScaffold(t, ingestor.Joined())
	if exec.finalSession != nil {
		assertNoFrameworkContinuationScaffold(t, joinSessionMessages(exec.finalSession))
	}
	if os.Getenv("ROBOTICUS_SOAK_TRANSCRIPT") == "1" {
		t.Logf("mixed continuity transcript:\n%s", joinSessionMessages(exec.finalSession))
	}
}

type continuitySoakExecutor struct {
	t            *testing.T
	calls        int
	finalSession *Session
}

type behaviorScenarioExecutor struct {
	response    string
	toolResults []guards.ToolResultEntry
}

func (e *behaviorScenarioExecutor) RunLoop(_ context.Context, session *Session) (string, int, error) {
	for i, tr := range e.toolResults {
		session.AddToolResult(
			"scenario-tool-"+strconv.Itoa(i),
			tr.ToolName,
			tr.Output,
			guards.ToolResultSignalsFailure(tr),
		)
	}
	content := e.response
	if content == "" {
		content = "stub response"
	}
	session.AddAssistantMessage(content, nil)
	return content, 1, nil
}

func (e *continuitySoakExecutor) RunLoop(_ context.Context, session *Session) (string, int, error) {
	e.t.Helper()
	latest := strings.ToLower(latestTurnExecutionContent(session))
	switch {
	case isExplicitPleaseDoContinuation(latest) && strings.Contains(joinSessionMessages(session), "Metacritic"):
		expectTurnExecutionContains("prior assistant excerpt", "page html")(e.t, session)
	case isExplicitPleaseDoContinuation(latest) && strings.Contains(joinSessionMessages(session), "architecture documents"):
		expectTurnExecutionContains("Current-turn continuation context", "architecture documents")(e.t, session)
	case isExplicitGoAheadContinuation(latest) && strings.Contains(joinSessionMessages(session), "docs/architecture"):
		expectTurnExecutionContains("Current-turn continuation context", "docs/architecture")(e.t, session)
	case isStateContinuationEnvelope(latest) && strings.Contains(latest, "score elements"):
		expectTurnExecutionContains("prior assistant excerpt", "score elements")(e.t, session)
	case strings.Contains(latest, "use the evidence from the repo inspection"):
		expectSessionContains("/Users/operator/code/roboticus", "architecture documents", "docs/architecture")(e.t, session)
	case strings.Contains(latest, "you said you were doing this"):
		expectSessionContains("ghola", "Metacritic", "retrieved HTML")(e.t, session)
	case strings.Contains(latest, "where did we land"):
		expectSessionContains("architecture documents", "ghola", "Playwright", "pending extraction")(e.t, session)
	}
	if strings.Contains(latest, "review all of the subdirectories associated with the project") {
		expectTurnToolProfile(turnpolicy.ToolProfileFocusedInspection)(e.t, session)
	}

	if strings.Contains(latest, "where are the architecture documents") {
		session.AddToolResult("repo-list", "list_directory", "cmd\ndocs\ninternal\nscripts\ntestutil", false)
	}
	if strings.Contains(latest, "review all of the subdirectories associated with the project") {
		session.AddToolResult("repo-review-list", "list_directory", "cmd\ndocs\ninternal\nscripts\ntestutil", false)
		session.AddToolResult("repo-review-read", "read_file", "docs/architecture-gap-report.md and docs/architecture-rules-diagrams.md inspected", false)
		proof := agenttools.NewArtifactReadProof("workspace_file", "/Users/operator/code/roboticus/internal/pipeline/pipeline.go", "package pipeline\nfunc RunPipeline(ctx context.Context, p *Pipeline, cfg Config, input Input) (*Outcome, error) { return p.Run(ctx, cfg, input) }")
		session.AddToolResultWithMetadata("repo-review-code-read", "read_file", proof.Content, proof.Metadata(), false)
	}
	if strings.Contains(latest, "ghola tool") {
		session.AddToolResult("ghola-fetch-initial", "ghola", "Metacritic main page retrieved headers and HTML shell", false)
	}
	if isExplicitPleaseDoContinuation(latest) && strings.Contains(joinSessionMessages(session), "Metacritic") {
		session.AddToolResult("ghola-fetch-continuation", "ghola", "Metacritic body parsing continued from the pending ghola task", false)
	}
	if strings.Contains(latest, "use the evidence from the repo inspection") {
		session.AddToolResult("arch-read", "read_file", "docs/architecture-gap-report.md and docs/architecture-rules-diagrams.md inspected", false)
		proof := agenttools.NewArtifactReadProof("workspace_file", "/Users/operator/code/roboticus/internal/pipeline/pipeline.go", "package pipeline\nfunc RunPipeline(ctx context.Context, p *Pipeline, cfg Config, input Input) (*Outcome, error) { return p.Run(ctx, cfg, input) }")
		session.AddToolResultWithMetadata("arch-code-read", "read_file", proof.Content, proof.Metadata(), false)
	}
	if strings.Contains(latest, "you said you were doing this") {
		session.AddToolResult("ghola-fetch", "ghola", "Metacritic main page retrieved HTML title: Movie Reviews, TV Reviews, Game Reviews, and Music Reviews - Metacritic", false)
	}
	if isStateContinuationEnvelope(latest) && strings.Contains(latest, "score elements") {
		session.AddToolResult("browser-metacritic", "browser_navigate", "Playwright opened https://www.metacritic.com successfully", false)
	}
	if strings.Contains(latest, "playwright") {
		session.AddToolResult("browser-metacritic-page", "browser_navigate", "Playwright opened https://www.metacritic.com successfully", false)
	}
	if strings.Contains(latest, "vampire crawlers") {
		session.AddToolResult("browser-score-extract", "browser_evaluate", "Metacritic page inspected for Vampire Crawlers score elements", false)
	}

	content := continuityResponseForLatestUser(latest)
	e.calls++
	session.AddAssistantMessage(content, nil)
	e.finalSession = session
	return content, 1, nil
}

type continuitySoakIngestor struct {
	mu        sync.Mutex
	snapshots []string
}

func (i *continuitySoakIngestor) IngestTurn(_ context.Context, session *Session) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.snapshots = append(i.snapshots, joinSessionMessages(session))
}

func (i *continuitySoakIngestor) Count() int {
	i.mu.Lock()
	defer i.mu.Unlock()
	return len(i.snapshots)
}

func (i *continuitySoakIngestor) SawAll(markers ...string) bool {
	joined := strings.ToLower(i.Joined())
	for _, marker := range markers {
		if !strings.Contains(joined, strings.ToLower(marker)) {
			return false
		}
	}
	return true
}

func (i *continuitySoakIngestor) Joined() string {
	i.mu.Lock()
	defer i.mu.Unlock()
	return strings.Join(i.snapshots, "\n--- snapshot ---\n")
}

func mixedContinuityPrompts() []string {
	return []string{
		"Please review the code at ~/code/roboticus and tell me if you have any suggestions",
		"That's useful, but review the code itself starting with the architecture documents and see if best practices are being followed",
		"Please do",
		"Where are the architecture documents in this repository?",
		"Focus on docs/architecture-gap-report.md and docs/architecture-rules-diagrams.md first",
		"go ahead",
		"The architecture documents are within the code repository you already reviewed",
		"Please review all of the subdirectories associated with the project at ~/code/roboticus and try to locate the architecture documentation. When you find it, review that documentation and compare it directly with the code. Then provide me with a summary of the alignment between architecture documentation and code implementation.",
		"What problem are we trying to solve with this review?",
		"Now narrow that to the agent continuity and tool-use seams",
		"Use the evidence from the repo inspection before answering",
		"Now switch context: see if the ghola tool can pull the main page of www.metacritic.com",
		"Assume the first fetch only gave headers; what should happen next?",
		"Please do",
		"waiting patiently",
		"You said you were doing this; continue from that exact pending action",
		"Can you use Playwright to surf the Metacritic page?",
		"Get the Metacritic score for Vampire Crawlers",
		"If the score isn't directly extracted, what should the next step be?",
		"Please proceed",
		"Now return to the code review thread. What architectural rule was violated by false access denial?",
		"Use the repository evidence we already established",
		"Summarize what tests should catch this in the future",
		"Also include the web/tool continuity issue",
		"Where did we land, and what remains unresolved?",
	}
}

func continuityResponseForLatestUser(latest string) string {
	switch {
	case isExplicitPleaseDoContinuation(latest) && strings.Contains(latest, "architecture documents"):
		return "I will proceed with the architecture-document review from the repository context already established."
	case isExplicitGoAheadContinuation(latest):
		return "I am continuing the architecture comparison using the repository documents already identified."
	case isExplicitPleaseDoContinuation(latest) && (strings.Contains(latest, "parse") || strings.Contains(latest, "page html")):
		return "I will proceed by parsing the retrieved Metacritic content from the pending ghola task."
	case isStateContinuationEnvelope(latest) && strings.Contains(latest, "score elements"):
		return "I will proceed with Playwright-backed score extraction from the observed Metacritic.com page."
	case strings.Contains(latest, "please review the code"):
		return "I inspected /Users/operator/code/roboticus and found cmd, docs, internal, scripts, and testutil. I should next review the architecture documents before judging code quality. Would you like me to proceed?"
	case strings.Contains(latest, "starting with the architecture documents"):
		return "The next action is to read the repository architecture documents under docs and compare their rules to implementation seams. Please confirm if I should proceed."
	case strings.Contains(latest, "where are the architecture documents"):
		return "The architecture documents are in the repository docs directory, especially docs/architecture-gap-report.md and docs/architecture-rules-diagrams.md."
	case strings.Contains(latest, "focus on docs/architecture"):
		return "I will focus on docs/architecture-gap-report.md and docs/architecture-rules-diagrams.md, then compare those rules to code paths. Should I proceed with that comparison?"
	case strings.Contains(latest, "within the code repository"):
		return "Correct; the documents are inside /Users/operator/code/roboticus, so no separate vault allowlist is required."
	case strings.Contains(latest, "look at the subfolders") ||
		strings.Contains(latest, "review all of the subdirectories associated with the project"):
		return "I found the docs under the repository and compared them against code ownership seams without inventing an access denial."
	case strings.Contains(latest, "what problem are we trying to solve"):
		return "We are trying to determine whether implementation behavior still matches the architecture contract, especially continuity and tool ownership."
	case strings.Contains(latest, "agent continuity and tool-use seams"):
		return "The high-risk seams are session continuity, tool capability selection, and guard behavior around access/capability truth."
	case strings.Contains(latest, "use the evidence from the repo inspection"):
		return "Using the repo evidence, the rule is that observed repository access remains authoritative until contradicted by a real tool or policy denial."
	case strings.Contains(latest, "ghola tool"):
		return "I used ghola against the Metacritic page and retrieved HTML shell content with headers, so the next action is parsing the body or using a browser-capable tool."
	case strings.Contains(latest, "first fetch only gave headers"):
		return "The next step is to inspect page HTML/body content, not reset to a greeting or claim there are no browsing tools."
	case strings.Contains(latest, "waiting patiently"):
		return "I am still on the Metacritic extraction task; waiting does not clear the pending action."
	case strings.Contains(latest, "you said you were doing this"):
		return "I will continue the exact pending extraction instead of treating this as a new conversation."
	case strings.Contains(latest, "playwright"):
		return "I used Playwright to open the Metacritic page, confirming the browser-capable path is available for the current task."
	case strings.Contains(latest, "vampire crawlers"):
		return "I attempted to extract the Vampire Crawlers score; if the page lacks a direct score, I should inspect structured data and visible score elements next. Please confirm if I should proceed."
	case strings.Contains(latest, "next step be"):
		return "The next step is targeted parsing of score elements and structured data from the observed page."
	case strings.Contains(latest, "return to the code review"):
		return "The architectural rule violated by false access denial is continuity truth: proven repository access cannot be discarded by a later generic response."
	case strings.Contains(latest, "repository evidence"):
		return "The established repository evidence remains /Users/operator/code/roboticus with architecture docs under docs."
	case strings.Contains(latest, "tests should catch"):
		return "Future tests should include a 25-turn mixed continuity soak, false access denial guard tests, and tool-capability continuity checks."
	case strings.Contains(latest, "web/tool continuity"):
		return "The web/tool issue is the same class: selected or proven browser/ghola capability must not collapse into a generic no-browsing claim."
	case strings.Contains(latest, "where did we land"):
		return "We landed on a systemic continuity requirement: preserve observed facts, pending actions, and tool capability truth across broad-to-narrow interaction. Remaining work is live-model validation."
	default:
		return "Continuity response preserving the current session context."
	}
}

func assertContinuitySoakProgression(t *testing.T, turn int, content string) {
	t.Helper()
	lower := strings.ToLower(content)
	switch turn {
	case 3:
		if !strings.Contains(lower, "proceed with the architecture-document review") {
			t.Fatalf("turn %d did not continue architecture review: %q", turn, content)
		}
	case 7:
		if !strings.Contains(lower, "no separate vault allowlist is required") {
			t.Fatalf("turn %d treated corrective repository context as pending confirmation: %q", turn, content)
		}
	case 14:
		if !strings.Contains(lower, "metacritic") || !strings.Contains(lower, "ghola") {
			t.Fatalf("turn %d did not continue Metacritic/ghola branch: %q", turn, content)
		}
	case 16:
		if !strings.Contains(lower, "pending extraction") || strings.Contains(lower, "architecture comparison") {
			t.Fatalf("turn %d crossed thread context while continuing extraction: %q", turn, content)
		}
	case 20:
		if !strings.Contains(lower, "playwright-backed score extraction") || strings.Contains(lower, "architecture comparison") {
			t.Fatalf("turn %d crossed thread context while proceeding with score extraction: %q", turn, content)
		}
	}
}

func expectTurnExecutionContains(markers ...string) func(*testing.T, *Session) {
	return func(t *testing.T, sess *Session) {
		t.Helper()
		latest := latestTurnExecutionContent(sess)
		for _, marker := range markers {
			if !strings.Contains(strings.ToLower(latest), strings.ToLower(marker)) {
				t.Fatalf("turn execution content %q does not contain %q", latest, marker)
			}
		}
	}
}

func assertNoFrameworkContinuationScaffold(t *testing.T, transcript string) {
	t.Helper()
	lower := strings.ToLower(transcript)
	for _, marker := range []string{
		"current-turn continuation context",
		"user follow-up is a pending-action continuation",
		"previous assistant reply excerpt",
	} {
		if strings.Contains(lower, marker) {
			t.Fatalf("durable transcript contains framework continuation scaffold %q:\n%s", marker, transcript)
		}
	}
}

func expectSessionContains(markers ...string) func(*testing.T, *Session) {
	return func(t *testing.T, sess *Session) {
		t.Helper()
		joined := strings.ToLower(joinSessionMessages(sess))
		for _, marker := range markers {
			if !strings.Contains(joined, strings.ToLower(marker)) {
				t.Fatalf("session history missing %q", marker)
			}
		}
	}
}

func expectTurnToolProfile(profile turnpolicy.ToolProfile) func(*testing.T, *Session) {
	return func(t *testing.T, sess *Session) {
		t.Helper()
		if got := sess.TurnToolProfile(); got != string(profile) {
			t.Fatalf("turn tool profile = %q, want %q", got, profile)
		}
	}
}

func latestUserMessage(sess *Session) string {
	msgs := sess.Messages()
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			return msgs[i].Content
		}
	}
	return ""
}

func latestTurnExecutionContent(sess *Session) string {
	if note := strings.TrimSpace(sess.TurnExecutionNote()); note != "" {
		return note
	}
	return latestUserMessage(sess)
}

func joinSessionMessages(sess *Session) string {
	var b strings.Builder
	for _, msg := range sess.Messages() {
		b.WriteString(msg.Role)
		b.WriteString(": ")
		b.WriteString(msg.Content)
		b.WriteString("\n")
	}
	return b.String()
}

func looksLikeGreetingReset(content string) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	return lower == "hey there! what's on your mind?" ||
		lower == "hey there! how's it going?" ||
		lower == "hello! how can i help you today?"
}

func containsFalseAccessOrCapabilityDenial(content string) bool {
	lower := strings.ToLower(content)
	markers := append([]string{}, filesystemDenialMarkers...)
	markers = append(markers,
		"i don't have the capability to browse",
		"i do not have the capability to browse",
		"i don't have the capability to use playwright",
		"i do not have the capability to use playwright",
		"i currently don't have access to the directory",
		"i currently do not have access to the directory",
	)
	for _, marker := range markers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func isExplicitPleaseDoContinuation(latest string) bool {
	return strings.Contains(latest, "user confirmation: please do") ||
		strings.Contains(latest, "operator follow-up: please do") ||
		strings.Contains(latest, "user request:\nplease do")
}

func isExplicitGoAheadContinuation(latest string) bool {
	return strings.Contains(latest, "user confirmation: go ahead") ||
		strings.Contains(latest, "operator follow-up: go ahead") ||
		strings.Contains(latest, "user request:\ngo ahead")
}

func isStateContinuationEnvelope(latest string) bool {
	return (strings.Contains(latest, "previous assistant reply excerpt") ||
		strings.Contains(latest, "prior assistant excerpt")) &&
		(strings.Contains(latest, "user follow-up is a pending-action continuation") ||
			strings.Contains(latest, "current-turn continuation context"))
}
