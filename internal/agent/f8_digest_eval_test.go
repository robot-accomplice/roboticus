//go:build f8eval

// F8 evaluation (docs/design/dreaming-f8-digest.md): replays stored sessions turn by turn through
// the context builder, with and without the runtime compaction digest, and measures what each
// request costs and how much of it a prefix cache can reuse from the previous turn's request.
//
//	KOPOS_F8_STORE=<store copy> KOPOS_F8_OUT=<file.jsonl> [KOPOS_F8_BUDGET=24576] \
//	  go test -tags f8eval -run TestF8DigestReplay -count=1 ./internal/agent/
//
// It reproduces the daemon's order: the turn reloads the last 50 persisted messages, then adds the
// new user message; the digest it may consume is the one the producer wrote after the previous
// turn, from that same 50-message window. No model runs: the compaction engine has no summarizer.
package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"kopos/internal/compaction"
	"kopos/internal/llm"
)

const (
	f8ReloadWindow      = 50   // db.LoadRecentContextMessages
	f8MinOlderWindow    = 2    // memory.compactionMinWindow
	f8DigestBudget      = 1024 // memory.compactionBudgetTokens
	f8DefaultInputBudge = 24576
)

type f8Row struct{ role, content, topic string }

type f8Turn struct {
	Session        string `json:"session"`
	Turn           int    `json:"turn"`
	Arm            string `json:"arm"`
	PromptTokens   int    `json:"prompt_tokens"`
	ReusedTokens   int    `json:"reused_tokens"`
	UncachedTokens int    `json:"uncached_tokens"`
	DigestUsed     bool   `json:"digest_used"`
	HistoryDepth   int    `json:"history_depth"`
	SameMessages   int    `json:"same_messages"` // leading messages equal to the previous request's
	FirstChanged   string `json:"first_changed"` // context kind and role of the first message that differs
}

func TestF8DigestReplay(t *testing.T) {
	path, out := os.Getenv("KOPOS_F8_STORE"), os.Getenv("KOPOS_F8_OUT")
	if path == "" || out == "" {
		t.Skip("set KOPOS_F8_STORE and KOPOS_F8_OUT")
	}
	budget := f8DefaultInputBudge
	if v, err := strconv.Atoi(os.Getenv("KOPOS_F8_BUDGET")); err == nil && v > 0 {
		budget = v
	}
	conn, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	sessions := f8Sessions(t, conn)
	f, err := os.Create(out)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	enc := json.NewEncoder(f)
	engine := compaction.NewEngine(nil)
	for _, sid := range sessions {
		rows := f8Messages(t, conn, sid)
		prev := map[string]string{}
		prevMsgs := map[string][]llm.Message{}
		turn := 0
		for u, r := range rows {
			if r.role != "user" {
				continue
			}
			turn++
			base := rows[:u]
			if len(base) > f8ReloadWindow {
				base = base[len(base)-f8ReloadWindow:]
			}
			digest, src, fp, ok := f8Digest(engine, base)
			for _, arm := range []string{"off", "on"} {
				cb := NewContextBuilder(func() ContextConfig { c := DefaultContextConfig(); c.MaxTokens = budget; return c }())
				cb.SetSystemPrompt("system prompt")
				if arm == "on" {
					cb.SetDigestProvider(func(string) ([]llm.Message, int, string, bool) { return digest, src, fp, ok })
				}
				sess := NewSession(sid, "agent", "Agent")
				for _, b := range base {
					switch b.role {
					case "user":
						sess.AddUserMessageWithParts(b.content, nil, b.topic)
					case "assistant":
						sess.AddAssistantMessageWithTopic(b.content, nil, b.topic)
					case "system":
						sess.AddStoredSystemMessage(b.content)
					}
				}
				sess.AddUserMessageWithParts(r.content, nil, r.topic)
				req := cb.BuildRequest(sess)
				text := f8Render(req.Messages)
				reused := f8CommonPrefix(prev[arm], text)
				prev[arm] = text
				same, changed := f8FirstChange(prevMsgs[arm], req.Messages)
				prevMsgs[arm] = req.Messages
				depth := 0
				for _, m := range req.Messages {
					if m.Role == "user" || m.Role == "assistant" {
						depth++
					}
				}
				row := f8Turn{Session: sid[:8], Turn: turn, Arm: arm,
					PromptTokens: llm.EstimateTokens(text), ReusedTokens: llm.EstimateTokens(text[:reused]),
					DigestUsed: arm == "on" && f8DigestShipped(req.Messages, digest), HistoryDepth: depth, SameMessages: same, FirstChanged: changed}
				row.UncachedTokens = row.PromptTokens - row.ReusedTokens
				if err := enc.Encode(row); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
}

// f8Digest is what the producer stores after a turn: the window minus the recent tail, compacted,
// kept only when the proof holds (the provider skips any other).
func f8Digest(engine *compaction.Engine, base []f8Row) ([]llm.Message, int, string, bool) {
	if len(base) <= compaction.KeepRecentMessages {
		return nil, 0, "", false
	}
	older := make([]llm.Message, 0, len(base))
	for _, b := range base[:len(base)-compaction.KeepRecentMessages] {
		older = append(older, llm.Message{Role: b.role, Content: b.content})
	}
	if len(older) < f8MinOlderWindow {
		return nil, 0, "", false
	}
	d, err := engine.Compact(context.Background(), older, f8DigestBudget)
	if err != nil || !d.Proof.AllPreserved || len(d.Messages) == 0 {
		return nil, 0, "", false
	}
	return d.Messages, len(older), compaction.MessageFingerprint(older[len(older)-1]), true
}

func f8DigestShipped(msgs, digest []llm.Message) bool {
	if len(digest) == 0 {
		return false
	}
	for _, m := range msgs {
		if m.Content == digest[0].Content {
			return true
		}
	}
	return false
}

// f8Render is the request as a prefix cache sees it: every message in order.
func f8Render(msgs []llm.Message) string {
	var b strings.Builder
	for _, m := range msgs {
		b.WriteString(m.Role)
		b.WriteByte('\n')
		b.WriteString(m.Content)
		b.WriteString("\n\x00")
	}
	return b.String()
}

func f8FirstChange(prev, cur []llm.Message) (int, string) {
	i := 0
	for i < len(prev) && i < len(cur) && prev[i].Role == cur[i].Role && prev[i].Content == cur[i].Content {
		i++
	}
	if i >= len(cur) || i >= len(prev) {
		return i, ""
	}
	snip := cur[i].Content
	if len(snip) > 60 {
		snip = snip[:60]
	}
	return i, string(cur[i].ContextKind) + "/" + cur[i].Role + ": " + snip
}

func f8CommonPrefix(a, b string) int {
	n := min(len(a), len(b))
	for i := 0; i < n; i++ {
		if a[i] != b[i] {
			return i
		}
	}
	return n
}

func f8Sessions(t *testing.T, conn *sql.DB) []string {
	rows, err := conn.Query(`SELECT session_id FROM session_messages GROUP BY session_id HAVING SUM(role = 'user') >= 3 ORDER BY session_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

func f8Messages(t *testing.T, conn *sql.DB, sid string) []f8Row {
	rows, err := conn.Query(`SELECT role, content, COALESCE(topic_tag, '') FROM session_messages
		WHERE session_id = ? AND role IN ('user', 'assistant', 'system') ORDER BY created_at ASC, rowid ASC`, sid)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []f8Row
	for rows.Next() {
		var r f8Row
		if err := rows.Scan(&r.role, &r.content, &r.topic); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}
