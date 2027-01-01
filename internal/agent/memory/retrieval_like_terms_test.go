package memory

import (
	"strings"
	"testing"

	"roboticus/internal/testutil"
)

// "_" and "%" are LIKE wildcards. Unescaped, the term "read_file" would also match "readXfile",
// and a term holding "%" would match every row, which brings back the browse-everything band the
// term matching replaced (F7).
func TestLikeAnyTerm_EscapesWildcards(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := t.Context()
	if _, err := store.ExecContext(ctx, `CREATE TABLE like_terms_probe (name TEXT)`); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"read_file", "readXfile", "100% done", "bash"} {
		if _, err := store.ExecContext(ctx, `INSERT INTO like_terms_probe VALUES (?)`, n); err != nil {
			t.Fatal(err)
		}
	}
	match := func(terms ...string) []string {
		cond, args := likeAnyTerm(terms, "name")
		rows, err := store.QueryContext(ctx, `SELECT name FROM like_terms_probe WHERE `+cond+` ORDER BY name`, args...)
		if err != nil {
			t.Fatalf("query %v: %v", terms, err)
		}
		defer func() { _ = rows.Close() }()
		var got []string
		for rows.Next() {
			var n string
			_ = rows.Scan(&n)
			got = append(got, n)
		}
		return got
	}
	if got := strings.Join(match("read_file"), ","); got != "read_file" {
		t.Errorf(`"read_file" must match only itself, got %q`, got)
	}
	if got := strings.Join(match("100%"), ","); got != "100% done" {
		t.Errorf(`"100%%" must match only the row that holds it, got %q`, got)
	}
	if cond, args := likeAnyTerm(nil, "name"); cond != "" || args != nil {
		t.Errorf("no terms must give no condition (match nothing), got %q %v", cond, args)
	}
}
