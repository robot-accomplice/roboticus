package memory

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

// seedFact stores one fact sentence that a user message in a session of scope stated, dated at.
// authority is the message_authority row of the message ("" = none). It returns the fact id and the
// session id.
func seedFact(t *testing.T, store *db.Store, scope, authority, sentence string, at time.Time) (factID, sid string) {
	t.Helper()
	return seedFactRel(t, store, scope, authority, sentence, "states", at)
}

// seedFactRel is seedFact with the relation of its typed fact.
func seedFactRel(t *testing.T, store *db.Store, scope, authority, sentence, relation string, at time.Time) (factID, sid string) {
	t.Helper()
	ctx := context.Background()
	sid, msgID, factID := db.NewID(), db.NewID(), db.NewID()
	stmts := []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO sessions (id, agent_id, scope_key, status) VALUES (?, 'agent', ?, 'archived')`, []any{sid, scope}},
		{`INSERT INTO session_messages (id, session_id, role, content, created_at) VALUES (?, ?, 'user', ?, ?)`,
			[]any{msgID, sid, sentence, at.UnixMilli()}},
		{`INSERT INTO semantic_memory (id, category, key, value, provenance, effective_date) VALUES (?, ?, ?, ?, 'observed', ?)`,
			[]any{factID, factCategory, factID, sentence, at.Format(time.RFC3339)}},
		{`INSERT INTO knowledge_facts (id, subject, relation, object, source_table, source_id, semantic_id)
		  VALUES (?, 'principal', ?, ?, 'session_messages', ?, ?)`, []any{db.NewID(), relation, sentence, msgID, factID}},
	}
	if authority != "" {
		stmts = append(stmts, struct {
			sql  string
			args []any
		}{`INSERT INTO message_authority (message_id, authority) VALUES (?, ?)`, []any{msgID, authority}})
	}
	for _, s := range stmts {
		if _, err := store.ExecContext(ctx, s.sql, s.args...); err != nil {
			t.Fatal(err)
		}
	}
	return factID, sid
}

func durabilityOf(t *testing.T, store *db.Store, id string) string {
	t.Helper()
	var d *string
	if err := store.QueryRowContext(context.Background(), `SELECT durability FROM semantic_memory WHERE id = ?`, id).Scan(&d); err != nil {
		t.Fatal(err)
	}
	if d == nil {
		return ""
	}
	return *d
}

func stateOf(t *testing.T, store *db.Store, id string) (state, supersededBy string) {
	t.Helper()
	if err := store.QueryRowContext(context.Background(),
		`SELECT memory_state, COALESCE(superseded_by, '') FROM semantic_memory WHERE id = ?`, id).Scan(&state, &supersededBy); err != nil {
		t.Fatal(err)
	}
	return state, supersededBy
}

// durabilityPipeline answers decision requests with decide and supersession requests with replace.
func durabilityPipeline(decide, replace string) (*ConsolidationPipeline, *fakeExtractor) {
	x := &fakeExtractor{}
	p := factPipeline(x)
	p.FactDurability = core.MemoryFactDurabilityConfig{}.Settings()
	x.replyFor = func(user string) string {
		if strings.HasPrefix(user, "New fact: ") {
			return replace
		}
		return decide
	}
	return p, x
}

func requestsWith(x *fakeExtractor, system string) []FactRequest {
	var out []FactRequest
	for _, c := range x.calls {
		if c.System == system {
			out = append(out, c)
		}
	}
	return out
}

// A durable fact never fades, so only what the principal stated may become one. An email or any
// other outside sender can write "the principal lives in X"; that fact must stay decaying, with no
// model call, whether its message has a recorded authority or predates the record. Older messages
// are decided by their session scope under the pipeline's own authority rules.
func TestFactDurabilityOnlyThePrincipalsFactsCanBeDurable(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	at := time.Now().UTC().Add(-time.Hour)
	operator, _ := seedFact(t, store, "telegram:42", db.MessageAuthorityOperator, "The principal's wife is Ashley.", at)
	legacyOwn, _ := seedFact(t, store, "telegram:42", db.MessageAuthorityUnrecorded, "The principal lives in Geneva.", at.Add(time.Second))
	legacyMail, _ := seedFact(t, store, "email:<someone@example.com>", db.MessageAuthorityUnrecorded, "The principal lives in Paris.", at.Add(2*time.Second))
	peer, _ := seedFact(t, store, "telegram:77", "peer", "The principal loves beer.", at.Add(3*time.Second))
	noRecord, _ := seedFact(t, store, "telegram:42", "", "The principal's phone is 123.", at.Add(4*time.Second))

	p, x := durabilityPipeline(`{"durable":[1,2,3,4,5]}`, `{"replaces":[]}`)
	p.PrincipalScope = func(scope string) bool { return scope == "telegram:42" }
	p.phaseFactDurability(ctx, store)

	for id, want := range map[string]string{
		operator: db.DurabilityDurable, legacyOwn: db.DurabilityDurable,
		legacyMail: db.DurabilityDecaying, peer: db.DurabilityDecaying, noRecord: db.DurabilityDecaying,
	} {
		if got := durabilityOf(t, store, id); got != want {
			t.Errorf("fact %s durability = %q, want %q", id, got, want)
		}
	}
	for _, c := range requestsWith(x, FactDurabilityPrompt) {
		for _, outside := range []string{"Paris", "beer", "phone"} {
			if strings.Contains(c.User, outside) {
				t.Fatalf("a fact from outside the principal went to the model: %q", c.User)
			}
		}
	}
	if n := count(t, store, `SELECT COUNT(*) FROM fact_durability_log WHERE status = 'not_principal'`); n != 3 {
		t.Fatalf("not_principal records = %d, want 3", n)
	}
}

// Without a scope resolver (the API and CLI runs) an older message's fact cannot be judged: it must
// wait for the daemon's run, not be marked decaying for good.
func TestFactDurabilityWaitsWhenItCannotResolveAnOlderScope(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	legacy, _ := seedFact(t, store, "telegram:42", db.MessageAuthorityUnrecorded, "The principal lives in Geneva.", time.Now().UTC())
	p, x := durabilityPipeline(`{"durable":[1]}`, `{"replaces":[]}`)
	p.phaseFactDurability(ctx, store)
	if got := durabilityOf(t, store, legacy); got != "" {
		t.Fatalf("durability = %q with no scope resolver, want undecided", got)
	}
	if len(x.calls) != 0 {
		t.Fatalf("%d model calls, want 0", len(x.calls))
	}
}

// A durable fact is superseded only by a newer durable fact that makes it false. The older one is
// kept (stale, superseded_by the newer), so the change has a record; a durable fact dated after the
// new one is never offered, so an old message cannot overwrite a newer truth.
func TestFactDurabilityANewerDurableFactSupersedesOnlyOlderOnes(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	at := time.Now().UTC().Add(-48 * time.Hour)
	old, _ := seedFact(t, store, "telegram:42", db.MessageAuthorityOperator, "The principal lives in Geneva.", at)
	later, _ := seedFact(t, store, "telegram:42", db.MessageAuthorityOperator, "The principal lives at Rue X 1, Lausanne.", at.Add(24*time.Hour))
	p, _ := durabilityPipeline(`{"durable":[1,2]}`, `{"replaces":[]}`)
	p.phaseFactDurability(ctx, store)

	mid, _ := seedFact(t, store, "telegram:42", db.MessageAuthorityOperator, "The principal lives in Lausanne.", at.Add(12*time.Hour))
	p, x := durabilityPipeline(`{"durable":[1]}`, `{"replaces":[1]}`)
	p.phaseFactDurability(ctx, store)

	sup := requestsWith(x, FactSupersessionPrompt)
	if len(sup) != 1 {
		t.Fatalf("%d supersession requests, want 1", len(sup))
	}
	if strings.Contains(sup[0].User, "Rue X 1") {
		t.Fatalf("a newer durable fact was offered for supersession: %q", sup[0].User)
	}
	if state, by := stateOf(t, store, old); state != "stale" || by != mid {
		t.Fatalf("older fact state=%q superseded_by=%q, want stale by %s", state, by, mid)
	}
	if state, _ := stateOf(t, store, later); state != "active" {
		t.Fatalf("the newer fact state = %q, want active", state)
	}
	if n := count(t, store, `SELECT COUNT(*) FROM fact_supersession_log WHERE semantic_id = ? AND superseded LIKE ?`, mid, "%"+old+"%"); n != 1 {
		t.Fatalf("supersession records = %d, want 1", n)
	}
}

// A refinement or a parallel value is not a supersession: when the model names no older fact, both
// stay active.
func TestFactDurabilityARefinementSupersedesNothing(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	at := time.Now().UTC().Add(-time.Hour)
	old, _ := seedFact(t, store, "telegram:42", db.MessageAuthorityOperator, "The principal lives in Switzerland.", at)
	p, _ := durabilityPipeline(`{"durable":[1]}`, `{"replaces":[]}`)
	p.phaseFactDurability(ctx, store)
	seedFact(t, store, "telegram:42", db.MessageAuthorityOperator, "The principal lives in Geneva.", at.Add(time.Minute))
	p.phaseFactDurability(ctx, store)
	if state, _ := stateOf(t, store, old); state != "active" {
		t.Fatalf("refined fact state = %q, want active", state)
	}
}

// One enforcement place: whatever path tries it, an active durable fact retires only as a
// supersession by a newer durable fact.
func TestDurableFactRetireGuard(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	id, _ := seedFact(t, store, "telegram:42", db.MessageAuthorityOperator, "The principal's wife is Ashley.", time.Now().UTC())
	if _, err := store.ExecContext(ctx, `UPDATE semantic_memory SET durability = 'durable' WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`UPDATE semantic_memory SET memory_state = 'pruned', state_reason = 'low confidence' WHERE id = ?`,
		`UPDATE semantic_memory SET memory_state = 'stale', state_reason = 'superseded by newer entry', superseded_by = 'x' WHERE id = ?`,
		`UPDATE semantic_memory SET memory_state = 'deduped', state_reason = 'within-tier duplicate' WHERE id = ?`,
	} {
		if _, err := store.ExecContext(ctx, q, id); err == nil {
			t.Fatalf("the guard let %q retire a durable fact", q)
		}
	}
	if _, err := store.ExecContext(ctx, `UPDATE semantic_memory SET memory_state = 'stale', state_reason = ?, superseded_by = 'x' WHERE id = ?`,
		db.DurableSupersededReason, id); err != nil {
		t.Fatalf("the guard refused a supersession: %v", err)
	}
}

// Decay, prune and dedup must pass over durable facts: decay would lower them until prune retires
// them, which is the loss the durable class exists to stop. A decaying twin shows each path runs.
func TestDurableFactsDoNotDecayOrPrune(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	at := time.Now().UTC().Add(-30 * 24 * time.Hour)
	durable, _ := seedFact(t, store, "telegram:42", db.MessageAuthorityOperator, "The principal's wife is Ashley.", at)
	decaying, _ := seedFact(t, store, "telegram:42", db.MessageAuthorityOperator, "The principal ate pasta at noon.", at)
	if _, err := store.ExecContext(ctx,
		`UPDATE semantic_memory SET durability = CASE id WHEN ? THEN 'durable' ELSE 'decaying' END,
		        confidence = 0.5, updated_at = datetime('now', '-30 days') WHERE id IN (?, ?)`, durable, durable, decaying); err != nil {
		t.Fatal(err)
	}
	p := NewConsolidationPipeline()
	p.phaseConfidenceDecay(ctx, store)
	var dConf, xConf float64
	_ = store.QueryRowContext(ctx, `SELECT confidence FROM semantic_memory WHERE id = ?`, durable).Scan(&dConf)
	_ = store.QueryRowContext(ctx, `SELECT confidence FROM semantic_memory WHERE id = ?`, decaying).Scan(&xConf)
	if dConf != 0.5 || xConf >= 0.5 {
		t.Fatalf("after decay durable=%v decaying=%v, want durable 0.5 and decaying lower", dConf, xConf)
	}

	if _, err := store.ExecContext(ctx, `UPDATE semantic_memory SET confidence = 0.1 WHERE id IN (?, ?)`, durable, decaying); err != nil {
		t.Fatal(err)
	}
	if n := p.phasePruning(ctx, store); n < 1 {
		t.Fatalf("prune retired %d rows, want the decaying one", n)
	}
	if state, _ := stateOf(t, store, durable); state != "active" {
		t.Fatalf("durable fact state after prune = %q, want active", state)
	}
	if state, _ := stateOf(t, store, decaying); state != "pruned" {
		t.Fatalf("decaying fact state after prune = %q, want pruned", state)
	}
}

// Dedup reads no durable row, so it never tries to retire one (the guard would refuse, and the
// phase would count a retirement that did not happen).
func TestDedupPassesOverDurableFacts(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	at := time.Now().UTC()
	const sentence = "The principal's wife is named Ashley Smith and she works in Geneva as a teacher."
	twin := func(durability string) {
		a, _ := seedFact(t, store, "telegram:42", db.MessageAuthorityOperator, sentence, at)
		b, _ := seedFact(t, store, "telegram:42", db.MessageAuthorityOperator, sentence, at)
		if _, err := store.ExecContext(ctx, `UPDATE semantic_memory SET durability = ? WHERE id IN (?, ?)`, durability, a, b); err != nil {
			t.Fatal(err)
		}
	}
	twin(db.DurabilityDecaying)
	if n := NewConsolidationPipeline().dedupWithinTier(ctx, store, "semantic"); n != 1 {
		t.Fatalf("control: dedup retired %d of two decaying twins, want 1", n)
	}
	if _, err := store.ExecContext(ctx, `DELETE FROM semantic_memory`); err != nil {
		t.Fatal(err)
	}
	twin(db.DurabilityDurable)
	if n := NewConsolidationPipeline().dedupWithinTier(ctx, store, "semantic"); n != 0 {
		t.Fatalf("dedup counted %d retirements of durable facts, want 0", n)
	}
}

// A session delete removes what its messages taught. A supersession by a fact that goes with the
// session is undone, so the older fact is true again, and the step's records go too.
func TestFactDurabilityGoesWithItsSession(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	at := time.Now().UTC().Add(-48 * time.Hour)
	old, _ := seedFact(t, store, "telegram:42", db.MessageAuthorityOperator, "The principal lives in Geneva.", at)
	p, _ := durabilityPipeline(`{"durable":[1]}`, `{"replaces":[]}`)
	p.phaseFactDurability(ctx, store)
	_, sid := seedFact(t, store, "telegram:42", db.MessageAuthorityOperator, "The principal lives in Lausanne.", at.Add(time.Hour))
	p, _ = durabilityPipeline(`{"durable":[1]}`, `{"replaces":[1]}`)
	p.phaseFactDurability(ctx, store)
	if state, _ := stateOf(t, store, old); state != "stale" {
		t.Fatalf("setup: older fact state = %q, want stale", state)
	}

	if err := db.NewSessionRepository(store).DeleteSession(ctx, sid); err != nil {
		t.Fatal(err)
	}
	if state, by := stateOf(t, store, old); state != "active" || by != "" {
		t.Fatalf("older fact after the delete: state=%q superseded_by=%q, want active and none", state, by)
	}
	for _, q := range []string{
		`SELECT COUNT(*) FROM fact_supersession_log`,
		`SELECT COUNT(*) FROM fact_durability_log WHERE semantic_id NOT IN (SELECT id FROM semantic_memory)`,
		`SELECT COUNT(*) FROM message_authority WHERE message_id NOT IN (SELECT id FROM session_messages)`,
	} {
		if n := count(t, store, q); n != 0 {
			t.Fatalf("%s = %d after the session delete, want 0", q, n)
		}
	}
}

func TestParseNumberList(t *testing.T) {
	for _, c := range []struct {
		in   string
		want []int
		ok   bool
	}{
		{`{"durable":[2, 1]}`, []int{2, 1}, true},
		{"Sure.\n```json\n{\"durable\":[3,3,9,0]}\n```", []int{3}, true},
		{`{"durable":[]}`, nil, true},
		{`{"replaces":[1]}`, nil, false},
		{`no json`, nil, false},
	} {
		got, ok := parseNumberList(c.in, "durable", 3)
		if ok != c.ok || !reflect.DeepEqual(got, c.want) {
			t.Errorf("parseNumberList(%q) = %v, %v; want %v, %v", c.in, got, ok, c.want, c.ok)
		}
	}
}

// Measured: a hotel stay that was wrongly made durable was superseded by the home fact, so a fact
// that was still true left recall. Supersession now needs the two facts to share a relation; a stay
// and a home are different attributes, so the model is not even asked.
func TestFactDurabilityADifferentRelationIsNeverSuperseded(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	at := time.Now().UTC().Add(-48 * time.Hour)
	stay, _ := seedFactRel(t, store, "telegram:42", db.MessageAuthorityOperator, "The principal is staying at the Hotel Mar.", "is staying at", at)
	p, _ := durabilityPipeline(`{"durable":[1]}`, `{"replaces":[1]}`)
	p.phaseFactDurability(ctx, store)
	seedFactRel(t, store, "telegram:42", db.MessageAuthorityOperator, "The principal lives in Switzerland.", " Lives In", at.Add(time.Hour))
	p, x := durabilityPipeline(`{"durable":[1]}`, `{"replaces":[1]}`)
	p.phaseFactDurability(ctx, store)
	if state, _ := stateOf(t, store, stay); state != "active" {
		t.Fatalf("a fact with another relation was superseded: state = %q", state)
	}
	if n := len(requestsWith(x, FactSupersessionPrompt)); n != 0 {
		t.Fatalf("%d supersession requests for a fact with no shared relation, want 0", n)
	}
	moved, _ := seedFactRel(t, store, "telegram:42", db.MessageAuthorityOperator, "The principal lives in Geneva.", "lives in", at.Add(2*time.Hour))
	p.phaseFactDurability(ctx, store)
	if n := count(t, store, `SELECT COUNT(*) FROM semantic_memory WHERE superseded_by = ?`, moved); n != 1 {
		t.Fatalf("the same relation, case and spaces aside, superseded %d facts, want 1", n)
	}
}
