package agent

import (
	"strings"
	"testing"
	"unicode/utf8"

	"roboticus/internal/llm"
)

// agentScalarFacts is the shared fact-preservation table for the agent-layer
// lossy compression sites. Each entry pairs a representative message with the
// load-bearing scalar(s) that the COMPRESSION defect class drops. The regression
// guarantee below runs each input through every lossy stage/site and asserts the
// scalar survives — before this fix a count sentence could be skeletonized to
// "[tool message]" or evicted by the salient-sentence target length.
var agentScalarFacts = []struct {
	name    string
	content string
	scalars []string
}{
	{
		name:    "tool result count",
		content: "Listing complete. There are 160 markdown files under docs/ and 42 JSON files under docs/architext/data, totaling 202 documentation artifacts in the repository.",
		scalars: []string{"160", "42", "202"},
	},
	{
		name:    "path and id",
		content: "The failing check is implemented in internal/agent/topic.go and was introduced by commit dcc362e1 during the v1.2.0 release cycle this past week.",
		scalars: []string{"internal/agent/topic.go", "dcc362e1", "v1.2.0"},
	},
}

// lossyStages enumerates the compact() ladder stages that reduce content.
var lossyStages = []CompactionStage{
	StageSelectiveTrim, StageSemanticCompress, StageTopicExtract, StageSkeleton,
}

// TestCompactLadder_PreservesToolScalars asserts every compaction stage keeps a
// tool message's scalars verbatim. Tool outputs are observed evidence; the
// skeleton stage previously collapsed them to "[tool message]".
func TestCompactLadder_PreservesToolScalars(t *testing.T) {
	cb := NewContextBuilder(DefaultContextConfig())
	for _, tc := range agentScalarFacts {
		for _, stage := range lossyStages {
			out := cb.compact(llm.Message{Role: "tool", Content: tc.content}, stage)
			for _, scalar := range tc.scalars {
				if !strings.Contains(out, scalar) {
					t.Errorf("%s @ stage %v: tool scalar %q dropped from %q", tc.name, stage, scalar, out)
				}
			}
		}
	}
}

// TestExtractSalientSentences_PreservesScalars asserts a count/ID-bearing
// sentence survives salient extraction even when surrounded by higher-scoring
// prose that would otherwise consume the target length.
func TestExtractSalientSentences_PreservesScalars(t *testing.T) {
	for _, tc := range agentScalarFacts {
		filler := strings.Repeat("The architecture review discussed many qualitative tradeoffs in depth. ", 6)
		input := filler + tc.content + " " + filler
		out := extractSalientSentences(input)
		for _, scalar := range tc.scalars {
			if !strings.Contains(out, scalar) {
				t.Errorf("%s: salient extraction dropped scalar %q from %q", tc.name, scalar, out)
			}
		}
	}
}

// TestExtractTopic_PreservesScalars asserts topic extraction (first sentence)
// does not strip a scalar that sits past the first sentence.
func TestExtractTopic_PreservesScalars(t *testing.T) {
	input := "This is a long framing sentence that introduces the topic at hand. The scan found 160 markdown files in docs/."
	out := extractTopic(input)
	if !strings.Contains(out, "160") {
		t.Errorf("extractTopic dropped count: %q", out)
	}
}

// TestTruncateRunes_UTF8Safe asserts truncation never splits a multi-byte rune
// (the task #19 UTF-8 corruption class).
func TestTruncateRunes_UTF8Safe(t *testing.T) {
	// 120 three-byte runes; a byte slice at [:120] would split rune #40.
	s := strings.Repeat("世", 200)
	out := truncateRunes(s, 120, "...")
	trimmed := strings.TrimSuffix(out, "...")
	if !utf8.ValidString(out) {
		t.Fatalf("truncateRunes produced invalid UTF-8: %q", out)
	}
	if utf8.RuneCountInString(trimmed) != 120 {
		t.Errorf("expected 120 runes, got %d", utf8.RuneCountInString(trimmed))
	}
	// No truncation when within cap.
	short := "短い"
	if got := truncateRunes(short, 120, "..."); got != short {
		t.Errorf("truncateRunes altered within-cap string: got %q want %q", got, short)
	}
}

// TestTopicSnippet_UTF8Safe asserts the topic-block snippet helper is rune-safe.
func TestTopicSnippet_UTF8Safe(t *testing.T) {
	s := strings.Repeat("世", 200)
	out := topicSnippet(s)
	if !utf8.ValidString(out) {
		t.Fatalf("topicSnippet produced invalid UTF-8: %q", out)
	}
	if utf8.RuneCountInString(out) != topicSnippetCap {
		t.Errorf("expected %d runes, got %d", topicSnippetCap, utf8.RuneCountInString(out))
	}
}
