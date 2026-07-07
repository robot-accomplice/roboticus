package agent

import (
	"strings"
	"testing"

	"roboticus/internal/compaction"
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
	fp := compaction.MessageFingerprint(messages[2]) // boundary = last covered (index sourceMessages-1)

	out, ok := consumeDigest(messages, digest, 3, fp)
	if !ok {
		t.Fatal("expected digest consumed")
	}
	if len(out) != 3 || out[0].Content != "[digest] facts preserved" || out[1].Content != "recent1" || out[2].Content != "recent2" {
		t.Fatalf("bad splice: %+v", out)
	}

	// Guards -> fall back (no consume).
	if _, ok := consumeDigest(messages, nil, 3, fp); ok {
		t.Fatal("empty digest must fall back")
	}
	if _, ok := consumeDigest(messages, digest, 0, fp); ok {
		t.Fatal("sourceMessages<=0 must fall back")
	}
	if _, ok := consumeDigest(messages, digest, 99, fp); ok {
		t.Fatal("sourceMessages>len (stale/reset) must fall back")
	}
	if _, ok := consumeDigest(messages, digest, 3, ""); ok {
		t.Fatal("empty boundary fingerprint (legacy) must fall back")
	}

	// Append-only growth: turns added after the digest must all survive (no gap).
	grown := append(append([]llm.Message(nil), messages...), mkMsg("assistant", "newer1"), mkMsg("user", "newer2"))
	out2, ok := consumeDigest(grown, digest, 3, fp)
	if !ok || len(out2) != 1+(len(grown)-3) {
		t.Fatalf("append-only splice wrong length: %d", len(out2))
	}
	if out2[len(out2)-1].Content != "newer2" {
		t.Fatalf("newest message lost in splice: %+v", out2)
	}
}

// TestConsumeDigest_SlidWindowFallsBack is the #2 regression: the digest was produced
// when the boundary (last covered) message sat at index sourceMessages-1. If the live
// window later SLID (front messages aged out of the reloaded window), the message now
// at that index is different — splicing at the stale count would DROP live, uncovered
// messages. The identity anchor must detect the mismatch and fall back to the ladder.
func TestConsumeDigest_SlidWindowFallsBack(t *testing.T) {
	digest := []llm.Message{mkMsg("system", "[digest]")}
	boundaryFP := compaction.MessageFingerprint(mkMsg("user", "old3")) // what the digest covered

	// Front aged out; the message now at index 2 is NOT the boundary the digest covered.
	slid := []llm.Message{
		mkMsg("assistant", "old2"), mkMsg("user", "mid-turn"), mkMsg("assistant", "recent1"), mkMsg("user", "recent2"),
	}
	if _, ok := consumeDigest(slid, digest, 3, boundaryFP); ok {
		t.Fatal("slid window must fall back (identity anchor), not splice at the stale count and drop live messages")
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

	// The digest covers the first 2 messages; boundary = the last covered one.
	boundaryFP := compaction.MessageFingerprint(sess.Messages()[1])
	cb.SetDigestProvider(func(sid string) ([]llm.Message, int, string, bool) {
		if sid != "s1" {
			return nil, 0, "", false
		}
		return []llm.Message{{Role: "system", Content: "[DIGEST] LOADBEARING-TOKEN-42 preserved"}}, 2, boundaryFP, true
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
