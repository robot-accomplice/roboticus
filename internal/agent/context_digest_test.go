package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"roboticus/internal/agent/memory"
	"roboticus/internal/compaction"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/testutil"
)

// TestConsumeDigest_EndToEnd_Persisted is the Finding-1 end-to-end proof across the
// REAL produce->consume path: the producer builds the digest from the persisted
// session_messages base (db.LoadRecentContextMessages), and the consumer reloads that
// SAME base. So the boundary fingerprint anchors to a message the consumer actually
// has, and the digest CONSUMES instead of falling back. This persists what the real
// pipeline persists (user + final-assistant only) and reloads through the shared
// loader — it does NOT hand-build a convenient list.
func TestConsumeDigest_EndToEnd_Persisted(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	sid := db.NewID()
	if _, err := store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, status) VALUES (?, 'a', 'active')`, sid); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	persist := func(role, content string) {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO session_messages (id, session_id, role, content) VALUES (?, ?, ?, ?)`,
			db.NewID(), sid, role, content); err != nil {
			t.Fatalf("persist: %v", err)
		}
	}
	for i := 0; i < 8; i++ {
		persist("user", "older question about the plan with 7 items")
		persist("assistant", "here is a longer answer with prose to compact")
	}
	persist("user", "RECENT-question-now")

	// Producer builds the digest from the persisted base.
	memory.NewManager(memory.DefaultConfig(), store).RunCompactionDigest(ctx, sid)

	// Consumer reloads the SAME persisted base via the shared loader.
	rows, err := store.LoadRecentContextMessages(ctx, sid)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	var reloaded []llm.Message
	for _, r := range rows {
		reloaded = append(reloaded, llm.Message{Role: r.Role, Content: r.Content})
	}

	rec, err := db.NewSessionDigestRepository(store).LoadLatest(ctx, sid)
	if err != nil || rec == nil {
		t.Fatalf("no digest: %v", err)
	}
	var digestMsgs []llm.Message
	if err := json.Unmarshal([]byte(rec.DigestMessagesJSON), &digestMsgs); err != nil {
		t.Fatalf("unmarshal digest: %v", err)
	}
	out, used := consumeDigest(reloaded, digestMsgs, rec.SourceMessages, rec.BoundaryFingerprint)
	if !used {
		t.Fatal("digest must CONSUME against the persisted reload (Finding 1 end-to-end); it fell back")
	}
	var joined string
	for _, m := range out {
		joined += " " + m.Content
	}
	if !strings.Contains(joined, "RECENT-question-now") {
		t.Fatal("recent tail must be preserved verbatim after the splice")
	}
}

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

	// When the reloaded window slid forward by 1 message but the anchor ("old3")
	// is still present at index 1, consumeDigest must locate the anchor and splice
	// right after it so every newer message survives without falling back to raw history.
	slidWithAnchor := []llm.Message{
		mkMsg("assistant", "old2"), mkMsg("user", "old3"), mkMsg("assistant", "recent1"), mkMsg("user", "recent2"),
	}
	out, ok := consumeDigest(slidWithAnchor, digest, 3, boundaryFP)
	if !ok {
		t.Fatal("slid window with anchor still present must splice at the anchor")
	}
	if len(out) != 3 || out[0].Content != "[digest]" || out[1].Content != "recent1" || out[2].Content != "recent2" {
		t.Fatalf("unexpected splice on slid window with anchor: %+v", out)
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
