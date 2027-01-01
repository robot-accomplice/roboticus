package memory

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

// sittingSession stores a session whose last turn is a follow-up ("The ride") that means nothing
// without its sitting. A message a day earlier is in the same session but not in the sitting. It
// returns the session id and the id of the follow-up message.
func sittingSession(t *testing.T, store *db.Store, at time.Time, replyTaint string) (sid, followUp string) {
	t.Helper()
	ctx := context.Background()
	sid = db.NewID()
	if _, err := store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key, status) VALUES (?, 'agent', 'telegram:42', 'archived')`, sid); err != nil {
		t.Fatal(err)
	}
	msg := func(role, content string, when time.Time) string {
		id := db.NewID()
		if _, err := store.ExecContext(ctx,
			`INSERT INTO session_messages (id, session_id, role, content, created_at) VALUES (?, ?, ?, ?, ?)`,
			id, sid, role, content, when.UnixMilli()); err != nil {
			t.Fatal(err)
		}
		return id
	}
	msg("user", "What is the weather in Geneva?", at.Add(-24*time.Hour))
	msg("assistant", "Rain all day.", at.Add(-24*time.Hour+time.Minute))
	msg("user", "Which service gets us to the airport on the 12th?", at.Add(-4*time.Minute))
	msg("assistant", "Bolt runs from the hotel; a ride takes 25 minutes.", at.Add(-3*time.Minute))
	followUp = msg("user", "The ride", at)
	if err := db.NewSessionRepository(store).StoreAssistantReply(ctx, db.NewID(), sid,
		"I will book a Bolt ride for 14:30 on 2026-12-12 and confirm by mail.", "", replyTaint); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ExecContext(ctx, `UPDATE session_messages SET created_at = ? WHERE session_id = ? AND role = 'assistant' AND created_at > ?`,
		at.Add(time.Minute).UnixMilli(), sid, at.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	return sid, followUp
}

const rideRecord = `{"request":"Asked to book a ride to the airport on 2026-12-12","answer":"Bolt ride from the hotel, 25 minutes","commitments":["Book a Bolt ride for 14:30 on 2026-12-12 and confirm by mail"],"open":[]}`

// summaryPipeline answers episode summary requests with reply and every other request with no fact.
func summaryPipeline(reply string) (*ConsolidationPipeline, *fakeExtractor) {
	x := &fakeExtractor{replyFor: func(user string) string {
		if strings.Contains(user, "\nPrincipal: ") && !strings.Contains(user, "Assistant before:") {
			return reply
		}
		return `{"facts":[]}`
	}}
	p := factPipeline(x)
	p.EpisodeSummary = summarySettings()
	return p, x
}

func summaryRequests(x *fakeExtractor) []FactRequest {
	var out []FactRequest
	for _, c := range x.calls {
		if c.System == EpisodeSummaryPrompt {
			out = append(out, c)
		}
	}
	return out
}

// F2: an episode summary held "Goal: The ride | Outcome: conversation". The record of a turn must
// say what was asked (complete, from its sitting), what was answered and what the assistant
// committed to, dated at the message, so recall can find it.
func TestEpisodeSummaryRecordsWhatATurnWasAbout(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	_, followUp := sittingSession(t, store, at, "")
	p, x := summaryPipeline(rideRecord)
	p.phaseFactExtraction(ctx, store)

	if n := p.phaseEpisodeSummaries(ctx, store); n != 3 {
		t.Fatalf("summaries written = %d, want 3 (one for each turn)", n)
	}
	var req FactRequest
	for _, r := range summaryRequests(x) {
		if strings.Contains(r.User, "Principal: The ride") {
			req = r
		}
	}
	if !strings.Contains(req.User, "Earlier principal: Which service gets us to the airport on the 12th?") ||
		!strings.Contains(req.User, "Earlier assistant: Bolt runs from the hotel") {
		t.Fatalf("the request lacks the sitting:\n%s", req.User)
	}
	if strings.Contains(req.User, "weather in Geneva") {
		t.Fatalf("the request holds a message from an earlier sitting:\n%s", req.User)
	}

	var content, contentJSON, created string
	if err := store.QueryRowContext(ctx,
		`SELECT e.content, e.content_json, e.created_at FROM episodic_memory e
		   JOIN episode_summary_log l ON l.episodic_id = e.id
		  WHERE l.message_id = ? AND e.classification = 'episode_summary' AND e.memory_state = 'active'`, followUp).
		Scan(&content, &contentJSON, &created); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Asked: Asked to book a ride to the airport on 2026-12-12", "Answered: Bolt ride", "Committed: Book a Bolt ride for 14:30"} {
		if !strings.Contains(content, want) {
			t.Fatalf("summary %q lacks %q", content, want)
		}
	}
	if created != at.Format("2006-01-02 15:04:05") {
		t.Fatalf("summary dated %s, want the message time %s (the age ranking reads it)", created, at.Format("2006-01-02 15:04:05"))
	}
	var rec struct {
		MessageID string `json:"message_id"`
	}
	if err := json.Unmarshal([]byte(contentJSON), &rec); err != nil || rec.MessageID != followUp {
		t.Fatalf("content_json %s does not name the message", contentJSON)
	}
	if n := count(t, store, `SELECT COUNT(*) FROM memory_fts WHERE source_table = 'episodic_memory' AND content LIKE '%Bolt ride%'`); n == 0 {
		t.Fatal("the summary is not in the keyword index")
	}

	if n := p.phaseEpisodeSummaries(ctx, store); n != 0 || len(summaryRequests(x)) != 3 {
		t.Fatalf("a second run summarized again: %d written, %d requests", n, len(summaryRequests(x)))
	}
}

// The facts of a message are its own rows: the record names them by id, and it waits for fact
// extraction, or the ids would be missing.
func TestEpisodeSummaryWaitsForFactsAndNamesThem(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	msgID := seedExchange(t, store, "telegram:42", "Our flight home leaves at 17:15 on the 12th.", time.Now().UTC().Add(-time.Hour))
	p, x := summaryPipeline(rideRecord)

	if n := p.phaseEpisodeSummaries(ctx, store); n != 0 || len(summaryRequests(x)) != 0 {
		t.Fatal("a turn was summarized before fact extraction was done with its message")
	}
	x.replyFor = func(user string) string {
		if strings.Contains(user, "Assistant before:") {
			return travelReply
		}
		return rideRecord
	}
	p.phaseFactExtraction(ctx, store)
	if n := p.phaseEpisodeSummaries(ctx, store); n != 1 {
		t.Fatalf("summaries written = %d, want 1", n)
	}
	var contentJSON string
	if err := store.QueryRowContext(ctx,
		`SELECT e.content_json FROM episodic_memory e JOIN episode_summary_log l ON l.episodic_id = e.id WHERE l.message_id = ?`, msgID).
		Scan(&contentJSON); err != nil {
		t.Fatal(err)
	}
	var rec struct {
		FactIDs []string `json:"fact_ids"`
	}
	if err := json.Unmarshal([]byte(contentJSON), &rec); err != nil || len(rec.FactIDs) != 1 {
		t.Fatalf("content_json %s does not name the message's fact", contentJSON)
	}
}

// "Thanks" is not worth a row (F12: the band filled with rows that said nothing). A skip is final:
// the turn is not sent again.
func TestEpisodeSummarySkipsATurnWithNothingToRemember(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	seedExchange(t, store, "telegram:42", "Thanks!", time.Now().UTC().Add(-time.Hour))
	p, x := summaryPipeline(`{"skip":true}`)
	p.phaseFactExtraction(ctx, store)

	if n := p.phaseEpisodeSummaries(ctx, store); n != 0 {
		t.Fatalf("summaries written = %d, want 0", n)
	}
	if n := count(t, store, `SELECT COUNT(*) FROM episodic_memory WHERE classification = 'episode_summary'`); n != 0 {
		t.Fatal("a skipped turn got a row")
	}
	if n := count(t, store, `SELECT COUNT(*) FROM episode_summary_log WHERE status = 'skipped'`); n != 1 {
		t.Fatal("the skip is not recorded")
	}
	p.phaseEpisodeSummaries(ctx, store)
	if len(summaryRequests(x)) != 1 {
		t.Fatalf("a skipped turn was sent again (%d requests)", len(summaryRequests(x)))
	}
}

// KOP-311: a turn that read outside-author text (a mail) can carry the mail's words into its reply,
// and so into its record. The record is marked like any episode of that turn, so distillation and
// the review rules treat it as outside text.
func TestEpisodeSummaryOfAnOutsideTurnIsMarked(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	_, followUp := sittingSession(t, store, time.Now().UTC().Add(-time.Hour), "read_inbox")
	p, _ := summaryPipeline(rideRecord)
	p.phaseFactExtraction(ctx, store)
	p.phaseEpisodeSummaries(ctx, store)

	if n := count(t, store, `SELECT COUNT(*) FROM episodic_untrusted_source u
		   JOIN episode_summary_log l ON l.episodic_id = u.episodic_id
		  WHERE l.message_id = ? AND u.source = 'read_inbox'`, followUp); n != 1 {
		t.Fatal("the record of a turn that read a mail is not marked")
	}
	if n := count(t, store, `SELECT COUNT(*) FROM episodic_untrusted_source`); n != 1 {
		t.Fatalf("%d records marked, want only the outside turn's", n)
	}
}

// A record goes with its session, as the facts do: the row, its embedding, the log (which holds the
// exact request text) and the reply marks. Promotion must not copy records into rows that outlive
// the session.
func TestEpisodeSummaryGoesWithItsSession(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	sid, _ := sittingSession(t, store, time.Now().UTC().Add(-time.Hour), "read_inbox")
	p, _ := summaryPipeline(rideRecord)
	p.phaseFactExtraction(ctx, store)
	p.phaseEpisodeSummaries(ctx, store)
	if _, err := store.ExecContext(ctx,
		`INSERT INTO embeddings (id, source_table, source_id, content_preview, embedding_blob, dimensions)
		 SELECT 'emb-' || id, 'episodic_memory', id, 'x', x'00000000', 1 FROM episodic_memory WHERE classification = 'episode_summary'`); err != nil {
		t.Fatal(err)
	}
	p.Distiller = &mockDistiller{outputs: []string{"The principal books rides to the airport."}}
	if promoted, _ := p.episodicPromotion(ctx, store); promoted != 0 {
		t.Fatalf("promotion copied %d groups of records into semantic rows", promoted)
	}

	if err := db.NewSessionRepository(store).DeleteSession(ctx, sid); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`SELECT COUNT(*) FROM episodic_memory WHERE classification = 'episode_summary'`,
		`SELECT COUNT(*) FROM embeddings WHERE source_table = 'episodic_memory'`,
		`SELECT COUNT(*) FROM episode_summary_log`,
		`SELECT COUNT(*) FROM message_untrusted_source`,
		`SELECT COUNT(*) FROM memory_fts WHERE content LIKE '%Bolt ride%'`,
	} {
		if n := count(t, store, q); n != 0 {
			t.Fatalf("%s = %d after the session delete, want 0", q, n)
		}
	}
}

func TestParseEpisodeRecord(t *testing.T) {
	for _, tc := range []struct {
		reply string
		ok    bool
		text  string
	}{
		{rideRecord, true, "Asked: Asked to book a ride to the airport on 2026-12-12 | Answered: Bolt ride from the hotel, 25 minutes | Committed: Book a Bolt ride for 14:30 on 2026-12-12 and confirm by mail"},
		{"```json\n{\"request\":\"Asked the time\",\"answer\":\"\",\"commitments\":[],\"open\":[\"which time zone\"]}\n```", true, "Asked: Asked the time | Open: which time zone"},
		{`{"skip":true}`, true, ""},
		{`{"request":"","answer":"x"}`, false, ""},
		{`not json`, false, ""},
	} {
		s, ok := ParseEpisodeRecord(tc.reply)
		if ok != tc.ok {
			t.Fatalf("%q: ok = %v, want %v", tc.reply, ok, tc.ok)
		}
		if ok && !s.Skip && s.Text() != tc.text {
			t.Fatalf("%q: text = %q, want %q", tc.reply, s.Text(), tc.text)
		}
	}
}

func summarySettings() core.EpisodeSummarySettings {
	return core.MemoryEpisodeSummaryConfig{}.Settings()
}

// The model reads the sitting to resolve "it" and "that". An earlier reply made from a mail can so
// carry the mail's words into the record of a clean turn, and that record must carry the mark too.
func TestEpisodeSummaryTakesTheMarkOfItsContext(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	sid, followUp := sittingSession(t, store, time.Now().UTC().Add(-time.Hour), "")
	if _, err := store.ExecContext(ctx,
		`INSERT INTO message_untrusted_source (message_id, source)
		 SELECT id, 'read_inbox' FROM session_messages WHERE session_id = ? AND content LIKE 'Bolt runs%'`, sid); err != nil {
		t.Fatal(err)
	}
	p, _ := summaryPipeline(rideRecord)
	p.phaseFactExtraction(ctx, store)
	p.phaseEpisodeSummaries(ctx, store)

	if n := count(t, store, `SELECT COUNT(*) FROM episodic_untrusted_source u
		   JOIN episode_summary_log l ON l.episodic_id = u.episodic_id
		  WHERE l.message_id = ? AND u.source = 'read_inbox'`, followUp); n != 1 {
		t.Fatal("the record of a turn whose context held a mail-made reply is not marked")
	}
}

// A scheduled job runs as a "user" message in a session with no platform. The f2 store copy got
// three records "Asked: Search the default mail inbox for emails from 'PayrollPlus'..." from such
// prompts; they took band places from what the principal really asked.
func TestEpisodeSummarySkipsAScheduledTask(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	seedExchange(t, store, ":0a5e40dfa7437a51", `{"task":"Search the inbox for new PayrollPlus mail"}`, time.Now().UTC().Add(-time.Hour))
	p, x := summaryPipeline(rideRecord)
	p.phaseFactExtraction(ctx, store)

	if n := p.phaseEpisodeSummaries(ctx, store); n != 0 || len(summaryRequests(x)) != 0 {
		t.Fatalf("a scheduled task prompt was summarized as a turn (%d written, %d requests)", n, len(summaryRequests(x)))
	}
}
