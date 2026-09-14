package db

import (
	"context"
	"strconv"
	"testing"
)

// The measurement must not repeat the mistake it exists to correct. Two no-argument reads are two
// different page states, not a repeat -- counting them as duplicates is exactly what turned an
// honest 15-22% repeat rate into a false 43% and nearly justified the wrong fix.
func TestTurnEfficiency_NoArgReadsAreNotRepeats(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	seedEffSession(t, store, ctx, "s1", []effCall{
		{"browser_read_page", "{}", "page one content"},
		{"browser_read_page", "{}", "page two content"},
		{"browser_read_page", "{}", "page three content"},
		{"browser_click", `{"ref":"e1"}`, "clicked"},
		{"browser_click", `{"ref":"e1"}`, "clicked"}, // THIS is a genuine repeat
	})
	got, err := store.LoadTurnEfficiency(ctx, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d sessions", len(got))
	}
	if got[0].RepeatedActions != 1 {
		t.Errorf("RepeatedActions = %d, want 1: three reads of `{}` are three page states, not repeats",
			got[0].RepeatedActions)
	}
}

// Redundant bytes is the measure that mattered: most large tool output was content the session had
// already received byte-identical.
func TestTurnEfficiency_CountsOnlyBytesAlreadyDelivered(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	big := make([]byte, 1000)
	for i := range big {
		big[i] = 'x'
	}
	seedEffSession(t, store, ctx, "s1", []effCall{
		{"http_fetch", `{"url":"https://a"}`, string(big)},
		{"http_fetch", `{"url":"https://a"}`, string(big)}, // identical: 1000 redundant bytes
		{"http_fetch", `{"url":"https://b"}`, "unique"},
	})
	got, _ := store.LoadTurnEfficiency(ctx, "", 10)
	if got[0].BytesRedundant != 1000 {
		t.Errorf("BytesRedundant = %d, want 1000 (one duplicate of a 1000-byte payload)", got[0].BytesRedundant)
	}
	if got[0].BytesServed != 2006 {
		t.Errorf("BytesServed = %d, want 2006 (all output, duplicates included)", got[0].BytesServed)
	}
}

// The act->read round trip is the framework charge this whole line of work is about: an observation
// issued immediately after the agent's own action, to learn what that action did.
func TestTurnEfficiency_CountsTheActThenReadRoundTrip(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	seedEffSession(t, store, ctx, "s1", []effCall{
		{"browser_click", `{"ref":"e1"}`, "ok"},
		{"browser_read_page", "{}", "page"}, // act -> read
		{"browser_click", `{"ref":"e2"}`, "ok"},
		{"browser_read_page", "{}", "page2"}, // act -> read
		{"browser_read_page", "{}", "page3"}, // read -> read: NOT the round trip
	})
	got, _ := store.LoadTurnEfficiency(ctx, "", 10)
	if got[0].ActThenRead != 2 {
		t.Errorf("ActThenRead = %d, want 2: only an observation right after an ACTION counts", got[0].ActThenRead)
	}
}

type effCall struct{ tool, input, output string }

func seedEffSession(t *testing.T, store *Store, ctx context.Context, sid string, calls []effCall) {
	t.Helper()
	if _, err := store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key, status, created_at, updated_at)
		 VALUES (?, 'a', 'k', 'active', datetime('now'), datetime('now'))`, sid); err != nil {
		t.Fatal(err)
	}
	turnID := NewID()
	if _, err := store.ExecContext(ctx,
		`INSERT INTO turns (id, session_id, created_at) VALUES (?, ?, datetime('now'))`, turnID, sid); err != nil {
		t.Fatal(err)
	}
	for i, c := range calls {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO tool_calls (id, turn_id, tool_name, input, output, status, created_at)
			 VALUES (?, ?, ?, ?, ?, 'success', datetime('now', ?))`,
			NewID(), turnID, c.tool, c.input, c.output, "+"+strconv.Itoa(i)+" seconds"); err != nil {
			t.Fatal(err)
		}
	}
}

// The read/act classification is the split every metric here rests on, and the predicate that draws
// it was wrong in a way that could not be seen from the numbers.
//
// It used `LIKE '%_get%'`, and in SQL LIKE the underscore is a single-character WILDCARD. So any
// action tool with "get" preceded by any one character classified as an observation:
// widget_create, budget_report, target_price, forget_me. The action/read split, ReadPercent, and
// the act->read round-trip count would all have been corrupted by it, silently and plausibly.
//
// It was latent -- no tool in the present registry trips it -- which is exactly how it survived a
// review: the output looked right. This test names the tools that break it, so the predicate cannot
// quietly revert to LIKE.
func TestTurnEfficiency_ActionToolsAreNotMisclassifiedAsReads(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	seedEffSession(t, store, ctx, "s1", []effCall{
		// Actions whose names trip the LIKE underscore wildcard. Every one of these is a mutation.
		{"widget_create", `{"a":1}`, "created"},
		{"budget_report", `{"a":2}`, "reported"},
		{"target_price", `{"a":3}`, "priced"},
		{"forget_me", `{"a":4}`, "forgotten"},
		// A genuine observation, to prove the predicate still classifies reads correctly rather
		// than having been narrowed until nothing matches.
		{"browser_read_page", `{"a":5}`, "page"},
	})

	got, err := store.LoadTurnEfficiency(ctx, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d sessions", len(got))
	}
	if got[0].Reads != 1 {
		t.Errorf("Reads = %d, want 1: only browser_read_page observes. The other four are mutations whose names merely contain \"get\" after some character, which the LIKE underscore wildcard matched.",
			got[0].Reads)
	}
	if got[0].Actions != 4 {
		t.Errorf("Actions = %d, want 4", got[0].Actions)
	}
}

// The literal underscore the predicate was always reaching for must still match: a tool genuinely
// named with an "_get" segment is an observation. Fixing the wildcard must not narrow the predicate
// into matching nothing, which would move the corruption to the other side of the split.
func TestTurnEfficiency_LiteralUnderscoreGetToolsStillCountAsReads(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	seedEffSession(t, store, ctx, "s1", []effCall{
		{"mcp_get_document", `{"a":1}`, "doc"},
		{"vault_get_path", `{"a":2}`, "path"},
		{"browser_click", `{"ref":"e1"}`, "clicked"},
	})

	got, err := store.LoadTurnEfficiency(ctx, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Reads != 2 {
		t.Errorf("Reads = %d, want 2: a tool with a literal \"_get\" segment observes", got[0].Reads)
	}
}
