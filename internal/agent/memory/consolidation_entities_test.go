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
		names := `[{"name":"Jonathan","type":"person"},{"name":"Ashley","type":"person"}]`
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
	p.PrincipalNames = []string{"Jonathan Machen", "Jonathan"}
	p.phaseFactExtraction(ctx, store)
	if n := p.phaseEntities(ctx, store); n != 2 {
		t.Fatalf("facts typed = %d, want 2", n)
	}

	if n := count(t, store, `SELECT COUNT(*) FROM relationship_memory WHERE entity_id = 'jonathan'`); n != 0 {
		t.Fatal("a name of the principal was stored as a contact")
	}
	if n := count(t, store, `SELECT COUNT(*) FROM relationship_memory WHERE entity_id = 'ashley' AND source = 'fact' AND interaction_count = 1`); n != 1 {
		t.Fatal("the person the principal named is not a contact")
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
