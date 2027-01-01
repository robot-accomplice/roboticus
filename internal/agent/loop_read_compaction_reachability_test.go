package agent

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

// TestSupersededReadCompaction_RunsOnTheSUCCESSPath is a reachability test, and it exists because
// the compaction it guards had never executed once in production.
//
// RECORDED EVIDENCE: `superseded_read_pages_compacted` has ZERO rows in the prod state.db across
// all recorded history, while turn 3c28a7a0 alone made 16 successful browser_read_page calls and
// then ran out of context.
//
// WHY IT COULD NOT RUN. The compaction hook lives in addToolResultAndRecord, behind
// `toolName == readPageToolName && !isError`. Every caller of addToolResultAndRecord is a failure
// path - out-of-surface, blocked-readonly, denied, invalid-arguments, unknown-tool - and passes
// isError=true. A SUCCESSFUL tool result is stored by recordToolSuccess (loop_act.go:146), which
// had no hook at all. So the `!isError` branch sat inside a function that success never reaches:
// reachable-looking code, unsatisfiable condition, silent for the life of the feature.
//
// The property under test is therefore reachability, not arithmetic: a superseded read must be
// compacted on the path real reads actually take.
func TestSupersededReadCompaction_RunsOnTheSUCCESSPath(t *testing.T) {
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		Context: NewContextBuilder(DefaultContextConfig()),
	})
	session := NewSession("sess-compaction-reach", "agent-1", "TestBot")
	session.AddUserMessage("compare these listings")

	first := readPagePayload("https://example.test/page-1", "first page body", 40)
	session.AddToolResultWithMetadata("tc-1", readPageToolName, first, nil, false)

	// A second, newer read arrives through the SUCCESS path, exactly as loop_act.go does it.
	ctx := llm.WithInferenceObserver(context.Background(), &recordingObserver{})
	loop.recordToolSuccess(ctx, session, llm.ToolCall{ID: "tc-2"}, readPageToolName, "{}",
		&tools.Result{Output: readPagePayload("https://example.test/page-2", "second page body", 40)},
		tools.ReplayFingerprint{}, 5)

	for _, m := range session.Messages() {
		if m.Role != "tool" || m.Name != readPageToolName {
			continue
		}
		if strings.Contains(m.Content, "page-1") && !strings.Contains(m.Content, "superseded") {
			t.Fatalf("the superseded read was left intact on the success path: its dead element refs "+
				"and stale text are still in context.\ncontent=%.200s", m.Content)
		}
	}
}

// shapedReadOutput is what the LIVE path actually stores as a read_page result. scrubBrowserDataAsPage
// (internal/agent/tools/browser_native.go:65) runs the payload through browser.ShapeReadPageForModel
// and returns SHAPED TEXT as the output, keeping the JSON only in metadata.
func shapedReadOutput(url string, elements int) string {
	var b strings.Builder
	b.WriteString("url: ")
	b.WriteString(url)
	b.WriteString("\ntitle: t\n")
	b.WriteString("40 interactive elements, most decision-relevant first:\n")
	for i := range elements {
		b.WriteString("  [e")
		b.WriteString(string(rune('a' + i%26)))
		b.WriteString("] link \"Some link label that is reasonably long\"\n")
	}
	return b.String()
}

// TestSupersededReadCompaction_HandlesTheSHAPEDPayloadTheLivePathStores is the second half of the
// same defect, and the reason the reachability fix alone is not enough.
//
// compactSupersededReadPages recovers url/title by json.Unmarshal-ing the message CONTENT into
// {result:{value:{url,title,text,elements}}}. The live path never stores that. scrubBrowserDataAsPage
// returns salience-SHAPED TEXT as the output and keeps the redacted JSON in METADATA, so the
// unmarshal fails and stripReadPageElements returns ok=false - a silent skip. Even reachable, the
// compaction would still have compacted nothing.
//
// The fix must read the structured fact from the typed metadata the framework already carries,
// never by re-parsing rendered text back into structure.
func TestSupersededReadCompaction_HandlesTheSHAPEDPayloadTheLivePathStores(t *testing.T) {
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{Context: NewContextBuilder(DefaultContextConfig())})
	session := NewSession("sess-compaction-shaped", "agent-1", "TestBot")
	session.AddUserMessage("compare these listings")

	meta1 := []byte(readPagePayload("https://example.test/page-1", "first page body", 40))
	session.AddToolResultWithMetadata("tc-1", readPageToolName,
		shapedReadOutput("https://example.test/page-1", 40), meta1, false)

	ctx := llm.WithInferenceObserver(context.Background(), &recordingObserver{})
	loop.recordToolSuccess(ctx, session, llm.ToolCall{ID: "tc-2"}, readPageToolName, "{}",
		&tools.Result{
			Output:   shapedReadOutput("https://example.test/page-2", 40),
			Metadata: []byte(readPagePayload("https://example.test/page-2", "second page body", 40)),
		},
		tools.ReplayFingerprint{}, 5)

	for _, m := range session.Messages() {
		if m.Role != "tool" || m.Name != readPageToolName {
			continue
		}
		if strings.Contains(m.Content, "page-1") && !strings.Contains(m.Content, "superseded") {
			t.Fatalf("the superseded read kept its full shaped element list: the compaction parses the "+
				"message CONTENT as JSON, but the live path stores shaped TEXT and puts the JSON in "+
				"metadata, so it silently compacts nothing.\ncontent=%.220s", m.Content)
		}
	}
}
