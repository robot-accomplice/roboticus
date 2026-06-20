package agent

import (
	"strings"
	"testing"

	"roboticus/internal/llm"
)

func mkMsg(role, content string) llm.Message { return llm.Message{Role: role, Content: content} }

// TestConsumeDigest covers the gap-free splice: the digest replaces the covered
// prefix and EVERY message after it is preserved verbatim (append-only safe), with
// guards that fall back when the coverage boundary is invalid.
func TestConsumeDigest(t *testing.T) {
	messages := []llm.Message{
		mkMsg("user", "old1"), mkMsg("assistant", "old2"), mkMsg("user", "old3"),
		mkMsg("assistant", "recent1"), mkMsg("user", "recent2"),
	}
	digest := []llm.Message{mkMsg("system", "[digest] facts preserved")}

	out, ok := consumeDigest(messages, digest, 3)
	if !ok {
		t.Fatal("expected digest consumed")
	}
	if len(out) != 3 || out[0].Content != "[digest] facts preserved" || out[1].Content != "recent1" || out[2].Content != "recent2" {
		t.Fatalf("bad splice: %+v", out)
	}

	// Guards -> fall back (no consume).
	if _, ok := consumeDigest(messages, nil, 3); ok {
		t.Fatal("empty digest must fall back")
	}
	if _, ok := consumeDigest(messages, digest, 0); ok {
		t.Fatal("sourceMessages<=0 must fall back")
	}
	if _, ok := consumeDigest(messages, digest, 99); ok {
		t.Fatal("sourceMessages>len (stale/reset) must fall back")
	}

	// Append-only growth: turns added after the digest must all survive (no gap).
	grown := append(append([]llm.Message(nil), messages...), mkMsg("assistant", "newer1"), mkMsg("user", "newer2"))
	out2, ok := consumeDigest(grown, digest, 3)
	if !ok || len(out2) != 1+(len(grown)-3) {
		t.Fatalf("append-only splice wrong length: %d", len(out2))
	}
	if out2[len(out2)-1].Content != "newer2" {
		t.Fatalf("newest message lost in splice: %+v", out2)
	}
}

// TestBuildRequest_ConsumesDigest is the end-to-end proof: when a digest provider
// is set, BuildRequest reduces the older history to the proof-backed digest (its
// load-bearing token reaches the request) while the recent tail stays verbatim.
func TestBuildRequest_ConsumesDigest(t *testing.T) {
	cfg := DefaultContextConfig()
	cfg.MaxTokens = 100000
	cb := NewContextBuilder(cfg)
	cb.SetSystemPrompt("sys")

	sess := NewSession("s1", "agent-id", "Test")
	sess.AddUserMessage("OLDQ-alpha-detail")
	sess.AddAssistantMessage("OLDA-beta-detail", nil)
	sess.AddUserMessage("RECENT-current-question")

	cb.SetDigestProvider(func(sid string) ([]llm.Message, int, bool) {
		if sid != "s1" {
			return nil, 0, false
		}
		return []llm.Message{{Role: "system", Content: "[DIGEST] LOADBEARING-TOKEN-42 preserved"}}, 2, true
	})

	req := cb.BuildRequest(sess)
	var joined string
	for _, m := range req.Messages {
		joined += m.Role + ":" + m.Content + "\n"
	}
	if !strings.Contains(joined, "LOADBEARING-TOKEN-42") {
		t.Fatalf("digest load-bearing token not in request:\n%s", joined)
	}
	if !strings.Contains(joined, "RECENT-current-question") {
		t.Fatalf("recent tail not preserved:\n%s", joined)
	}
	if strings.Contains(joined, "OLDQ-alpha-detail") || strings.Contains(joined, "OLDA-beta-detail") {
		t.Fatalf("older history not replaced by digest:\n%s", joined)
	}
}
