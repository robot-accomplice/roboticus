package memory

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"kopos/internal/db"
	"kopos/testutil"
)

// entityReplies answers fact extraction with two facts, and entity typing with the names of each
// fact it is sent, as a model would.
func entityReplies(user string) string {
	if strings.HasPrefix(user, "Message date:") {
		return `{"facts":[
 {"subject":"The principal","predicate":"is staying at","object":"Melia Madeira Mare","sentence":"The principal is staying at the Melia Madeira Mare in Madeira."},
 {"subject":"Jonathan","predicate":"is married to","object":"Ashley","sentence":"Jonathan is married to Ashley."}]}`
	}
	var parts []string
	for _, line := range strings.Split(strings.TrimSpace(user), "\n") {
		id, sentence, _ := strings.Cut(line, "\t")
		names := `[{"name":"Jonathan","type":"person"},{"name":"Jon.Machen","type":"person"},{"name":"Ashley","type":"person"},{"name":"Ashley Machen","type":"person"}]`
		if strings.Contains(sentence, "Melia") {
			names = `[{"name":"Melia Madeira Mare","type":"place"},{"name":"Madeira","type":"place"}]`
		}
		parts = append(parts, fmt.Sprintf(`{"id":%q,"names":%s}`, id, names))
	}
	return `{"facts":[` + strings.Join(parts, ",") + `]}`
}

func count(t *testing.T, store *db.Store, query string, args ...any) int {
	t.Helper()
	var n int
	if err := store.QueryRowContext(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// relationship_memory was empty: people named in speech made no row (F5). Facts now give contacts
// and places, a place is linked to who a fact connects to it, the principal is never a contact,
// recall serves both with their facts, and deleting the session removes all of it.
func TestEntitiesFromFactsReachRecallAndGoWithTheSession(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	msgID := seedExchange(t, store, "telegram:42", "My wife Ashley and I are at the Melia Madeira Mare in Madeira.", time.Now().UTC().Add(-time.Hour))
	if _, err := store.ExecContext(ctx,
		`INSERT INTO relationship_memory (id, entity_id, entity_name, interaction_count) VALUES ('m1', 'bob', 'Bob', 4)`); err != nil {
		t.Fatal(err)
	}
	p := factPipeline(&fakeExtractor{replyFor: entityReplies})
	p.PrincipalNames = []string{"Jonathan Machen", "Jon"}
	p.phaseFactExtraction(ctx, store)
	if n := p.phaseEntities(ctx, store); n != 2 {
		t.Fatalf("facts typed = %d, want 2", n)
	}

	if n := count(t, store, `SELECT COUNT(*) FROM relationship_memory WHERE entity_id IN ('jonathan', 'jon.machen')`); n != 0 {
		t.Fatal("a name of the principal was stored as a contact")
	}
	if n := count(t, store, `SELECT COUNT(*) FROM relationship_memory WHERE entity_id = 'ashley' AND source = 'fact' AND interaction_count = 1`); n != 1 {
		t.Fatal("the person the principal named is not a contact")
	}
	if n := count(t, store, `SELECT COUNT(*) FROM relationship_memory WHERE entity_id = 'ashley machen'`); n != 1 {
		t.Fatal("a person who shares the principal's family name was taken for the principal")
	}
	if n := count(t, store, `SELECT COUNT(*) FROM place_memory`); n != 2 {
		t.Fatalf("places = %d, want 2", n)
	}
	if n := count(t, store, `SELECT COUNT(*) FROM entity_links WHERE from_table = 'principal' AND relation = 'is staying at'`); n != 2 {
		t.Fatalf("principal links = %d, want 2", n)
	}

	r := NewRetriever(DefaultRetrievalConfig(), DefaultTierBudget(), store)
	var place, contact string
	for _, ev := range r.retrieveRelationshipEvidence(ctx, "what is the weather in Madeira", RetrievalKeyword, 4000) {
		if ev.SourceTable == db.EntityTablePlace {
			place = ev.Content
		}
	}
	if !strings.Contains(place, "Madeira: place") || !strings.Contains(place, "the principal is staying at") ||
		!strings.Contains(place, "The principal is staying at the Melia Madeira Mare in Madeira.") {
		t.Fatalf("place evidence = %q", place)
	}
	for _, ev := range r.retrieveRelationshipEvidence(ctx, "Ashley", RetrievalKeyword, 4000) {
		if ev.SourceTable == db.EntityTableContact && strings.HasPrefix(ev.Content, "Ashley") {
			contact = ev.Content
		}
	}
	if !strings.Contains(contact, "facts: Jonathan is married to Ashley.") {
		t.Fatalf("contact evidence = %q", contact)
	}

	var sid string
	if err := store.QueryRowContext(ctx, `SELECT session_id FROM session_messages WHERE id = ?`, msgID).Scan(&sid); err != nil {
		t.Fatal(err)
	}
	if err := db.NewSessionRepository(store).DeleteSession(ctx, sid); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`SELECT COUNT(*) FROM place_memory`, `SELECT COUNT(*) FROM entity_links`,
		`SELECT COUNT(*) FROM entity_mentions`, `SELECT COUNT(*) FROM entity_typing_log`,
		`SELECT COUNT(*) FROM relationship_memory WHERE source = 'fact'`} {
		if n := count(t, store, q); n != 0 {
			t.Fatalf("%s = %d after the session was deleted", q, n)
		}
	}
	if n := count(t, store, `SELECT COUNT(*) FROM relationship_memory WHERE id = 'm1' AND interaction_count = 4`); n != 1 {
		t.Fatal("deleting a session changed a contact from an @name mention")
	}
}

// A typing request keeps its text in the log row of every fact it holds. If it held facts of two
// sessions, deleting one session would leave its sentences in the other session's log rows. So a
// request holds the facts of one session only.
func TestEntityTypingRequestHoldsOneSession(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	seedExchange(t, store, "telegram:42", "We are in Madeira.", time.Now().UTC().Add(-2*time.Hour))
	seedExchange(t, store, "telegram:42", "Ashley is my wife.", time.Now().UTC().Add(-time.Hour))
	x := &fakeExtractor{replyFor: entityReplies}
	p := factPipeline(x)
	p.phaseFactExtraction(ctx, store)
	x.calls = nil
	p.phaseEntities(ctx, store)

	if len(x.calls) != 2 {
		t.Fatalf("typing requests = %d, want 2 (one for each session)", len(x.calls))
	}
	for _, c := range x.calls {
		if n := strings.Count(strings.TrimSpace(c.User), "\n") + 1; n != 2 {
			t.Fatalf("a request holds %d facts, want the 2 of one session: %q", n, c.User)
		}
	}
}

// Entity rows and the facts that name them carry no scope tags. Under a scope filter recall must
// not serve them: it fails closed, as it does for any memory without tags.
func TestEntityEvidenceFailsClosedUnderAScopeFilter(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	seedExchange(t, store, "telegram:42", "We are at the Melia Madeira Mare in Madeira.", time.Now().UTC().Add(-time.Hour))
	p := factPipeline(&fakeExtractor{replyFor: entityReplies})
	p.phaseFactExtraction(ctx, store)
	p.phaseEntities(ctx, store)
	r := NewRetriever(DefaultRetrievalConfig(), DefaultTierBudget(), store)

	if len(r.placeEvidence(ctx, "weather in Madeira", RetrievalKeyword)) == 0 {
		t.Fatal("no place evidence without a scope filter: the test proves nothing")
	}
	scoped := WithScopes(ctx, ScopeConstraint{Scope: db.Scope{Kind: "project", ID: "p1"}, Mode: ScopeFilter})
	if ev := r.placeEvidence(scoped, "weather in Madeira", RetrievalKeyword); len(ev) != 0 {
		t.Fatalf("place evidence under a scope filter: %+v", ev)
	}
	contact := r.withContactContext(scoped, Evidence{SourceTable: db.EntityTableContact, SourceID: "x", Content: "Ashley"})
	if contact.Content != "Ashley" {
		t.Fatalf("contact context under a scope filter: %q", contact.Content)
	}
}
