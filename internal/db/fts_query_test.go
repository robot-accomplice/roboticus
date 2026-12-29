package db

import (
	"context"
	"testing"
)

// WHY. A natural question must reach a stored fact that shares only its topic words with the
// question. "where are we on holiday" must not require "where", "are" and "we" to be in the row.
func TestAnyTermFTSQuery_DropsFunctionWordsAndMatchesAnyTerm(t *testing.T) {
	for q, want := range map[string]string{
		"where are we on holiday?":            `content : ("holiday"*)`,
		"which hotel are we staying at":       `content : ("hotel"* OR "staying"*)`,
		`what is Ashley's "email" (address)*`: `content : ("ashley's"* OR "email"* OR "address"*)`,
		"what is it":                          ``,
		"Hotel hotel":                         `content : ("hotel"*)`,
	} {
		if got := AnyTermFTSQuery(q); got != want {
			t.Errorf("%q: want %s, got %s", q, want, got)
		}
	}
}

// WHY. The query must parse in FTS5 and find a row by one term of the question; the all-terms
// query of the current search finds nothing for the same question.
func TestAnyTermFTSQuery_FindsARowTheAllTermsQueryMisses(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	if _, err := store.ExecContext(ctx,
		`INSERT INTO memory_fts (content, category, source_table, source_id) VALUES (?, 'fact', 'semantic_memory', 'r1')`,
		"We are staying at the Melia Madeira Mare hotel"); err != nil {
		t.Fatal(err)
	}
	count := func(q string) int {
		var n int
		if err := store.QueryRowContext(ctx, `SELECT count(*) FROM memory_fts WHERE memory_fts MATCH ?`, q).Scan(&n); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return n
	}
	question := "which hotels did we book"
	if n := count(SanitizeFTSQuery(question)); n != 0 {
		t.Fatalf("all-terms query should miss, found %d", n)
	}
	if n := count(AnyTermFTSQuery(question)); n != 1 {
		t.Fatalf("any-term query should find the row by the stem of hotels, found %d", n)
	}
}

// WHY. memory_fts indexes source_table too. An any-term query that searched every column would
// match every row through a question word such as "memory".
func TestAnyTermFTSQuery_SearchesOnlyTheContentColumn(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	if _, err := store.ExecContext(ctx,
		`INSERT INTO memory_fts (content, category, source_table, source_id) VALUES ('the printer jams', 'fact', 'semantic_memory', 'r1')`); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := store.QueryRowContext(ctx, `SELECT count(*) FROM memory_fts WHERE memory_fts MATCH ?`,
		AnyTermFTSQuery("what is in semantic memory")).Scan(&n); err != nil || n != 0 {
		t.Fatalf("want no match through source_table, got %d (%v)", n, err)
	}
}
