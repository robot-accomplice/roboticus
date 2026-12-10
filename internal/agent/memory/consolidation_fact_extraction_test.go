package memory

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/testutil"
)

// fakeExtractor answers every request with reply, or with err, and records what it was sent.
type fakeExtractor struct {
	reply    string
	err      error
	block    bool                     // wait until the request is cancelled
	replyFor func(user string) string // when set, the reply for each request
	during   func()                   // when set, runs while the request is in flight
	calls    []FactRequest
}

func (f *fakeExtractor) ExtractFacts(ctx context.Context, req FactRequest) (FactCall, error) {
	f.calls = append(f.calls, req)
	if f.during != nil {
		f.during()
	}
	call := FactCall{Model: "test-model", Request: "req:" + req.User}
	if f.block {
		<-ctx.Done()
		return call, ctx.Err()
	}
	if f.err != nil {
		return call, f.err
	}
	call.Response = f.reply
	if f.replyFor != nil {
		call.Response = f.replyFor(req.User)
	}
	return call, nil
}

const travelReply = `{"facts":[{"subject":"the principal","predicate":"return flight","object":"Geneva 17:15","valid_until":"2026-12-12","sentence":"The principal's return flight to Geneva departs at 17:15 on 2026-12-12."}]}`

// seedExchange stores one session with an assistant message, a principal message and a reply,
// and returns the principal message id. at is the principal message time.
func seedExchange(t *testing.T, store *db.Store, scope, principal string, at time.Time) string {
	t.Helper()
	ctx := context.Background()
	sid := db.NewID()
	if _, err := store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key, status) VALUES (?, 'agent', ?, 'archived')`, sid, scope); err != nil {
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
	msg("assistant", "Where are you flying home from?", at.Add(-time.Minute))
	id := msg("user", principal, at)
	msg("assistant", "Noted.", at.Add(time.Minute))
	return id
}

func factPipeline(x FactExtractor) *ConsolidationPipeline {
	p := NewConsolidationPipeline()
	p.FactExtractor = x
	p.FactExtraction = core.MemoryFactExtractionConfig{}.Settings()
	return p
}

// The principal states a fact that memory must recall later: the step must store it as a typed
// fact (triple, speaker, validity window, source message) AND as a searchable sentence dated at
// the message, because search reads semantic_memory and the age ranking reads the date.
func TestFactExtractionStoresTypedFactsFromPrincipalMessages(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	msgID := seedExchange(t, store, "telegram:42", "Our return flight to Geneva departs at 17:15 on the 12th.", at)
	x := &fakeExtractor{reply: travelReply}

	if n := factPipeline(x).phaseFactExtraction(ctx, store); n != 1 {
		t.Fatalf("facts written = %d, want 1", n)
	}

	if len(x.calls) != 1 {
		t.Fatalf("requests = %d, want 1", len(x.calls))
	}
	req := x.calls[0]
	if req.System != FactExtractionSystemPrompt || req.MaxTokens != core.DefaultFactExtractionMaxTokens {
		t.Fatalf("request does not use the bake-off prompt and token limit: %+v", req)
	}
	for _, want := range []string{"Message date: 2026-12-07 (Monday)", "Assistant before: Where are you flying home from?", "Principal: Our return flight", "Assistant after: Noted."} {
		if !strings.Contains(req.User, want) {
			t.Fatalf("request text lacks %q:\n%s", want, req.User)
		}
	}

	var value, effective, semID string
	if err := store.QueryRowContext(ctx,
		`SELECT id, value, effective_date FROM semantic_memory WHERE category = 'fact'`).Scan(&semID, &value, &effective); err != nil {
		t.Fatal(err)
	}
	if value != "The principal's return flight to Geneva departs at 17:15 on 2026-12-12. (until 2026-12-12)" {
		t.Fatalf("sentence row = %q", value)
	}
	if effective != "2026-12-07 10:00:00" {
		t.Fatalf("effective_date = %q, want the message time", effective)
	}
	var prov string
	_ = store.QueryRowContext(ctx, `SELECT provenance FROM semantic_memory WHERE id = ?`, semID).Scan(&prov)
	// A model extracted the fact from a session that may have handled outside-author text, so it
	// must not carry the operator's trust tier; recall discloses where it came from.
	if prov != string(ProvenanceObserved) {
		t.Fatalf("provenance = %q, want %q", prov, ProvenanceObserved)
	}

	var subj, rel, obj, srcTable, srcID, speaker, until, link string
	if err := store.QueryRowContext(ctx,
		`SELECT subject, relation, object, source_table, source_id, speaker, valid_until, semantic_id FROM knowledge_facts`).
		Scan(&subj, &rel, &obj, &srcTable, &srcID, &speaker, &until, &link); err != nil {
		t.Fatal(err)
	}
	if subj != "the principal" || rel != "return flight" || obj != "Geneva 17:15" {
		t.Fatalf("triple = %q %q %q", subj, rel, obj)
	}
	if srcTable != "session_messages" || srcID != msgID || speaker != "telegram:42" || until != "2026-12-12" || link != semID {
		t.Fatalf("provenance = %s/%s speaker %q until %q semantic %q", srcTable, srcID, speaker, until, link)
	}

	var status, request, response string
	var attempts, strict, written int
	if err := store.QueryRowContext(ctx,
		`SELECT status, attempts, strict_parse, facts_written, request, response FROM fact_extraction_log WHERE message_id = ?`, msgID).
		Scan(&status, &attempts, &strict, &written, &request, &response); err != nil {
		t.Fatal(err)
	}
	if status != "ok" || attempts != 1 || strict != 1 || written != 1 || response != travelReply || !strings.HasPrefix(request, "req:") {
		t.Fatalf("log row = %s attempts %d strict %d written %d request %q response %q", status, attempts, strict, written, request, response)
	}
}

// A message already extracted must not be sent again: every run would otherwise re-read the
// whole history on the shared model server.
func TestFactExtractionDoesNotSendAMessageTwice(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	seedExchange(t, store, "telegram:42", "We have a rental car.", time.Now().UTC())
	x := &fakeExtractor{reply: `{"facts":[]}`}
	p := factPipeline(x)
	p.phaseFactExtraction(ctx, store)
	p.phaseFactExtraction(ctx, store)
	if len(x.calls) != 1 {
		t.Fatalf("requests = %d, want 1", len(x.calls))
	}
}

// A failed or unparsable extraction is tried again, but only up to the limit: at temperature 0
// the same input gives the same reply, so trying forever only burns idle time.
func TestFactExtractionRetriesUpToMaxAttempts(t *testing.T) {
	for name, x := range map[string]*fakeExtractor{
		"error":    {err: errors.New("server down")},
		"unparsed": {reply: "I cannot do that."},
	} {
		t.Run(name, func(t *testing.T) {
			store := testutil.TempStore(t)
			ctx := context.Background()
			msgID := seedExchange(t, store, "telegram:42", "We have a rental car.", time.Now().UTC())
			p := factPipeline(x)
			for range core.DefaultFactExtractionMaxAttempts + 2 {
				p.phaseFactExtraction(ctx, store)
			}
			if len(x.calls) != core.DefaultFactExtractionMaxAttempts {
				t.Fatalf("requests = %d, want %d", len(x.calls), core.DefaultFactExtractionMaxAttempts)
			}
			var status string
			var attempts int
			_ = store.QueryRowContext(ctx, `SELECT status, attempts FROM fact_extraction_log WHERE message_id = ?`, msgID).Scan(&status, &attempts)
			if status != name || attempts != core.DefaultFactExtractionMaxAttempts {
				t.Fatalf("log = %s after %d attempts", status, attempts)
			}
		})
	}
}

// Extraction must never run at the same time as a turn (principal, 2026-12-09): a running request
// is cancelled when a turn starts, the cancel is not counted as an attempt, and no further
// message is sent in that run.
func TestFactExtractionYieldsToATurn(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	first := seedExchange(t, store, "telegram:42", "We have a rental car.", time.Now().UTC().Add(-time.Hour))
	seedExchange(t, store, "telegram:42", "We love wine.", time.Now().UTC())
	var busy atomic.Bool
	x := &fakeExtractor{block: true, during: func() { busy.Store(true) }} // a turn starts during the request
	p := factPipeline(x)
	p.TurnBusy = busy.Load
	p.FactExtraction.TurnPoll = time.Millisecond

	done := make(chan int, 1)
	go func() { done <- p.phaseFactExtraction(ctx, store) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("extraction kept the model server after a turn started")
	}
	if len(x.calls) != 1 {
		t.Fatalf("requests = %d, want 1 (no request after the turn started)", len(x.calls))
	}
	var status string
	var attempts int
	_ = store.QueryRowContext(ctx, `SELECT status, attempts FROM fact_extraction_log WHERE message_id = ?`, first).Scan(&status, &attempts)
	if status != "cancelled" || attempts != 0 {
		t.Fatalf("log = %s after %d attempts, want cancelled after 0", status, attempts)
	}

	// The next idle run sends the cancelled message again.
	busy.Store(false)
	x.block, x.reply, x.during = false, `{"facts":[]}`, nil
	p.phaseFactExtraction(ctx, store)
	if len(x.calls) != 3 {
		t.Fatalf("requests after the next run = %d, want 3", len(x.calls))
	}
}

// A run takes at most UnitsPerRun messages, so a long backlog never holds the model server for long.
func TestFactExtractionTakesAtMostUnitsPerRun(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	base := time.Now().UTC().Add(-time.Hour)
	for i := range 3 {
		seedExchange(t, store, "telegram:42", "We love wine.", base.Add(time.Duration(i)*time.Minute))
	}
	x := &fakeExtractor{reply: `{"facts":[]}`}
	p := factPipeline(x)
	p.FactExtraction.UnitsPerRun = 2
	p.phaseFactExtraction(ctx, store)
	if len(x.calls) != 2 {
		t.Fatalf("requests = %d, want 2", len(x.calls))
	}
}

// With no extractor or with the step disabled, the step does nothing and the run records why.
func TestFactExtractionRecordsWhyItDidNothing(t *testing.T) {
	store := testutil.TempStore(t)
	seedExchange(t, store, "telegram:42", "We love wine.", time.Now().UTC())
	for name, p := range map[string]*ConsolidationPipeline{
		"no extractor": factPipeline(nil),
		"disabled": func() *ConsolidationPipeline {
			p := factPipeline(&fakeExtractor{})
			p.FactExtraction.Enabled = false
			return p
		}(),
	} {
		t.Run(name, func(t *testing.T) {
			ctx, notes := withPhaseNotes(context.Background())
			if n := p.phaseFactExtraction(ctx, store); n != 0 {
				t.Fatalf("facts written = %d", n)
			}
			if o := notes.outcome(phaseFactExtractionName, 0); o.Reason == "" {
				t.Fatalf("no reason recorded: %+v", o)
			}
		})
	}
}

func TestParseFactReplySeparatesStrictFromRepaired(t *testing.T) {
	// Schema validity is a scored criterion of the bake-off: a reply wrapped in a fence or prose
	// must count as parsed (its facts are written) but not as strict.
	const obj = `{"facts":[{"subject":"we","predicate":"fly home on","object":"2026-12-12","valid_until":null,"sentence":"We fly home on 2026-12-12."}]}`
	cases := []struct {
		name           string
		in             string
		strict, parsed bool
		facts          int
	}{
		{"bare object", obj, true, true, 1},
		{"fenced", "```json\n" + obj + "\n```", false, true, 1},
		{"prose first", "Here are the facts: " + obj, false, true, 1},
		{"not json", "The principal flies home on Friday.", false, false, 0},
		{"empty list", `{"facts":[]}`, true, true, 0},
		{"fact without sentence is dropped", `{"facts":[{"subject":"a","predicate":"b","object":"c","sentence":" "}]}`, true, true, 0},
	}
	for _, c := range cases {
		facts, strict, parsed := ParseFactReply(c.in)
		if strict != c.strict || parsed != c.parsed || len(facts) != c.facts {
			t.Errorf("%s: strict=%v parsed=%v facts=%d, want %v %v %d", c.name, strict, parsed, len(facts), c.strict, c.parsed, c.facts)
		}
	}
}

// A principal message in a live session with no reply yet waits: its exchange is not finished, and
// the reply is part of what the model reads.
func TestFactExtractionWaitsForAnUnansweredMessage(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	sid := db.NewID()
	if _, err := store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key, status) VALUES (?, 'agent', 'telegram:42', 'active')`, sid); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO session_messages (id, session_id, role, content, created_at) VALUES (?, ?, 'user', 'We love wine.', ?)`,
		db.NewID(), sid, time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	x := &fakeExtractor{reply: `{"facts":[]}`}
	factPipeline(x).phaseFactExtraction(ctx, store)
	if len(x.calls) != 0 {
		t.Fatalf("requests = %d, want 0 for an unanswered message", len(x.calls))
	}
}

// A fact row must embed as its sentence: its key is a hash, and "fact:1a2b...: sentence" would put
// noise in the vector that the bake-off did not measure. Other rows keep "key: value".
func TestSemanticBackfillEmbedsAFactAsItsSentence(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	for _, r := range [][3]string{{factCategory, "fact:0011223344556677", "We love wine."}, {"preference", "seat", "aisle"}} {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO semantic_memory (id, category, key, value) VALUES (?, ?, ?, ?)`, db.NewID(), r[0], r[1], r[2]); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := store.QueryContext(ctx, semanticBackfillQuery, "v1", factCategory, 10)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	got := map[string]bool{}
	for rows.Next() {
		var id, text string
		if err := rows.Scan(&id, &text); err != nil {
			t.Fatal(err)
		}
		got[text] = true
	}
	if !got["We love wine."] || !got["seat: aisle"] || len(got) != 2 {
		t.Fatalf("embedding texts = %v", got)
	}
}

// Deleting a conversation must delete what extraction kept of it: the extraction record (it holds
// the exact request bytes), the typed facts, and each fact sentence that no other conversation
// also states. A sentence another conversation states stays.
func TestDeletingASessionDeletesItsExtractedFacts(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	at := time.Now().UTC().Add(-time.Hour)
	gone := seedExchange(t, store, "telegram:42", "We love wine and we have a rental car.", at)
	kept := seedExchange(t, store, "telegram:42", "We love wine.", at.Add(time.Minute))
	const wine = `{"subject":"we","predicate":"love","object":"wine","valid_until":null,"sentence":"We love wine."}`
	const car = `{"subject":"we","predicate":"have","object":"a rental car","valid_until":null,"sentence":"We have a rental car."}`
	x := &fakeExtractor{replyFor: func(user string) string {
		if strings.Contains(user, "rental car") {
			return `{"facts":[` + wine + `,` + car + `]}`
		}
		return `{"facts":[` + wine + `]}`
	}}
	factPipeline(x).phaseFactExtraction(ctx, store)

	var sid string
	_ = store.QueryRowContext(ctx, `SELECT session_id FROM session_messages WHERE id = ?`, gone).Scan(&sid)
	if err := db.NewSessionRepository(store).DeleteSession(ctx, sid); err != nil {
		t.Fatal(err)
	}

	count := func(q string, args ...any) int {
		var n int
		if err := store.QueryRowContext(ctx, q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(`SELECT COUNT(*) FROM fact_extraction_log WHERE message_id = ?`, gone); n != 0 {
		t.Fatalf("extraction records of the deleted session = %d", n)
	}
	if n := count(`SELECT COUNT(*) FROM knowledge_facts WHERE source_id = ?`, gone); n != 0 {
		t.Fatalf("typed facts of the deleted session = %d", n)
	}
	if n := count(`SELECT COUNT(*) FROM semantic_memory WHERE category = 'fact' AND value = 'We have a rental car.'`); n != 0 {
		t.Fatal("a sentence only the deleted session stated is still stored")
	}
	if n := count(`SELECT COUNT(*) FROM semantic_memory WHERE category = 'fact' AND value = 'We love wine.'`); n != 1 {
		t.Fatal("a sentence another session also states was deleted")
	}
	if n := count(`SELECT COUNT(*) FROM knowledge_facts WHERE source_id = ?`, kept); n != 1 {
		t.Fatalf("typed facts of the kept session = %d, want 1", n)
	}
}

// A conversation deleted while its extraction request runs must keep nothing: the reply arrives
// after the delete, so the write must check that the message still exists.
func TestFactExtractionWritesNothingForASessionDeletedDuringTheRequest(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	msgID := seedExchange(t, store, "telegram:42", "Our return flight to Geneva departs at 17:15 on the 12th.", time.Now().UTC())
	var sid string
	_ = store.QueryRowContext(ctx, `SELECT session_id FROM session_messages WHERE id = ?`, msgID).Scan(&sid)
	x := &fakeExtractor{reply: travelReply, during: func() {
		if err := db.NewSessionRepository(store).DeleteSession(ctx, sid); err != nil {
			t.Error(err)
		}
	}}
	if n := factPipeline(x).phaseFactExtraction(ctx, store); n != 0 {
		t.Fatalf("facts written = %d, want 0", n)
	}
	for _, q := range []string{
		`SELECT COUNT(*) FROM semantic_memory WHERE category = 'fact'`,
		`SELECT COUNT(*) FROM knowledge_facts`,
		`SELECT COUNT(*) FROM fact_extraction_log`,
	} {
		var n int
		_ = store.QueryRowContext(ctx, q).Scan(&n)
		if n != 0 {
			t.Fatalf("%s = %d after the session was deleted", q, n)
		}
	}
}

// A short message often names no subject ("There's also a jacuzzi"): the subject is in an earlier
// message, and without it extraction returned no fact. The request carries the earlier principal
// messages as context, with the rule that marks them as context; the first message of a session
// gets the measured prompt alone.
func TestExtractionCarriesEarlierPrincipalMessages(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	at := time.Now().UTC().Add(-time.Hour)
	first := seedExchange(t, store, "telegram:42", "Our hotel is the Melia Madeira Mare.", at.Add(-10*time.Minute))
	var sid string
	if err := store.QueryRowContext(ctx, `SELECT session_id FROM session_messages WHERE id = ?`, first).Scan(&sid); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO session_messages (id, session_id, role, content, created_at) VALUES (?, ?, 'user', ?, ?), (?, ?, 'assistant', 'Nice.', ?)`,
		db.NewID(), sid, "Could be.  There's also a jacuzzi", at.UnixMilli(), db.NewID(), sid, at.Add(time.Minute).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	x := &fakeExtractor{reply: `{"facts":[]}`}
	factPipeline(x).phaseFactExtraction(ctx, store)

	if len(x.calls) != 2 {
		t.Fatalf("requests = %d, want 2", len(x.calls))
	}
	if x.calls[0].System != FactExtractionSystemPrompt || strings.Contains(x.calls[0].User, earlierLinePrefix) {
		t.Fatal("the first message of a session did not get the measured prompt alone")
	}
	if !strings.HasPrefix(x.calls[1].User, earlierLinePrefix+"Our hotel is the Melia Madeira Mare.\n") {
		t.Fatalf("the later message does not carry the earlier one: %q", x.calls[1].User)
	}
	if x.calls[1].System != FactPrompt(true, false) || !strings.Contains(x.calls[1].System, "context only") {
		t.Fatal("a request with earlier messages did not get the rule that marks them as context")
	}
}
