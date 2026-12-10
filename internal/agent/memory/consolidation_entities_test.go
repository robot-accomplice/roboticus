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
		id, sentence, isFact := strings.Cut(line, "\t")
		if !isFact {
			continue
		}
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
		if n := strings.Count(c.User, "\t"); n != 2 {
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

// seedFacts writes one session with a principal message and the facts extraction returns for it.
func seedFacts(t *testing.T, store *db.Store, at time.Time, facts string) {
	t.Helper()
	seedExchange(t, store, "telegram:42", "message", at)
	p := factPipeline(&fakeExtractor{reply: `{"facts":[` + facts + `]}`})
	p.phaseFactExtraction(context.Background(), store)
}

// People have nicknames: "Ash" is Ashley, "Jon" is the principal. A name the model says is another
// form of a known name joins that entity and is kept as an alias. A name keeps the table it is in
// (the hotel is a place, not also a contact). A link goes from the fact's subject only.
func TestEntityNicknamesTablesAndSubjectLinks(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	seedFacts(t, store, time.Now().UTC().Add(-3*time.Hour),
		`{"subject":"The principal","predicate":"is staying at","object":"Melia Madeira Mare","sentence":"The principal is staying at the Melia Madeira Mare."},
		 {"subject":"Ashley","predicate":"is","object":"the principal's wife","sentence":"Ashley is the principal's wife."}`)
	seedFacts(t, store, time.Now().UTC().Add(-time.Hour),
		`{"subject":"Ash","predicate":"is booking dinner in","object":"Funchal","sentence":"Ash is booking dinner at Akoa in Funchal."},
		 {"subject":"Jon","predicate":"is flying to","object":"Geneva","sentence":"Jon is flying to Geneva on easyJet."},
		 {"subject":"Melia Madeira Mare","predicate":"has","object":"an indoor pool","sentence":"Melia Madeira Mare has an indoor pool."}`)
	reply := func(user string) string {
		var parts []string
		for _, line := range strings.Split(strings.TrimSpace(user), "\n") {
			id, s, isFact := strings.Cut(line, "\t")
			if !isFact {
				continue
			}
			names := `[]`
			switch {
			case strings.HasPrefix(s, "The principal is staying"):
				names = `[{"name":"Melia Madeira Mare","type":"place"}]`
			case strings.HasPrefix(s, "Ashley is"):
				names = `[{"name":"Ashley","type":"person"}]`
			case strings.HasPrefix(s, "Ash is"):
				names = `[{"name":"Ash","type":"person","same_as":"Ashley"},{"name":"Akoa","type":"organization"},{"name":"Funchal","type":"place"}]`
			case strings.HasPrefix(s, "Jon is"):
				names = `[{"name":"Jon","type":"person","same_as":"the principal"},{"name":"Geneva","type":"place"},{"name":"easyJet","type":"organization"}]`
			case strings.HasPrefix(s, "Melia"):
				names = `[{"name":"Melia Madeira Mare","type":"organization"}]`
			}
			parts = append(parts, fmt.Sprintf(`{"id":%q,"names":%s}`, id, names))
		}
		return `{"facts":[` + strings.Join(parts, ",") + `]}`
	}
	x := &fakeExtractor{replyFor: reply}
	p := factPipeline(x)
	p.phaseEntities(ctx, store)

	if !strings.Contains(x.calls[len(x.calls)-1].User, knownLinePrefix+"Ashley (person or organization)") {
		t.Fatalf("the second request does not list the names memory holds: %d calls, %q", len(x.calls), x.calls[len(x.calls)-1].User)
	}
	if n := count(t, store, `SELECT COUNT(*) FROM relationship_memory WHERE entity_id IN ('ash', 'jon')`); n != 0 {
		t.Fatal("a nickname became a contact of its own")
	}
	if n := count(t, store, `SELECT interaction_count FROM relationship_memory WHERE entity_id = 'ashley'`); n != 2 {
		t.Fatalf("Ashley is named in %d facts, want 2 (one by her nickname)", n)
	}
	if n := count(t, store, `SELECT COUNT(*) FROM entity_aliases WHERE alias_key = 'ash' AND entity_key = 'ashley'`); n != 1 {
		t.Fatal("the nickname was not kept as an alias")
	}
	if n := count(t, store, `SELECT COUNT(*) FROM relationship_memory WHERE entity_id = 'melia madeira mare'`); n != 0 {
		t.Fatal("the hotel is a place and also a contact")
	}
	if n := count(t, store, `SELECT mention_count FROM place_memory WHERE place_id = 'melia madeira mare'`); n != 2 {
		t.Fatalf("hotel mentions = %d, want 2", n)
	}
	if n := count(t, store, `SELECT COUNT(*) FROM entity_links WHERE from_key = 'ashley' AND place_key = 'funchal'`); n != 1 {
		t.Fatal("the subject known by a nickname is not linked to the place")
	}
	if n := count(t, store, `SELECT COUNT(*) FROM entity_links WHERE from_key = 'principal' AND place_key = 'geneva'`); n != 1 {
		t.Fatal("the principal, named by a nickname, is not linked to the place")
	}
	if n := count(t, store, `SELECT COUNT(*) FROM entity_links WHERE from_key IN ('easyjet', 'akoa')`); n != 0 {
		t.Fatal("an entity that is not the subject of the fact was linked to its place")
	}

	r := NewRetriever(DefaultRetrievalConfig(), DefaultTierBudget(), store)
	var line string
	for _, ev := range r.retrieveRelationshipEvidence(ctx, "Ashley", RetrievalKeyword, 4000) {
		if strings.HasPrefix(ev.Content, "Ashley") {
			line = ev.Content
		}
	}
	if !strings.Contains(line, "also called: Ash") {
		t.Fatalf("recall does not show the nickname: %q", line)
	}
}
