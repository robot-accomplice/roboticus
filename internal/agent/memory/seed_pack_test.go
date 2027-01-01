package memory

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/testutil"
)

const sampleOperatorPackYAML = `
id: swiss-vat-expert
version: "1.0.0"
author: Jonathan Machen
trust: operator
description: Swiss VAT rules and filing lessons
facts:
  - key: standard_rate
    category: tax
    value: The standard Swiss VAT rate is 8.1% as of 2024-01-01.
  - key: filing_deadline
    category: tax
    value: Quarterly Swiss VAT returns are due 60 days after quarter end.
lessons:
  - key: estv_60_days
    situation: Preparing quarterly Swiss VAT reminder
    mistake: Scheduled reminder for 30 days after quarter end
    lesson: Use the 60-day ESTV deadline instead of 30 days
    class: compliance
procedures:
  - name: vat_quarter_close
    steps: |
      1. Export quarterly ledger
      2. Check 8.1% / 2.6% / 3.8% splits
      3. Present draft to operator
questions:
  - question: What is the standard Swiss VAT rate?
    expected: "8.1%"
`

func TestParseSeedPack_ValidationErrorsAreActionable(t *testing.T) {
	bad := `
id: Invalid ID!
trust: superadmin
facts:
  - key: dup
    value: first
  - key: dup
    value: ""
`
	_, err := ParseSeedPack([]byte(bad))
	if err == nil {
		t.Fatal("expected validation error for malformed pack")
	}
	msg := err.Error()
	for _, want := range []string{"id", "version is required", "author is required", "trust must be", "duplicate"} {
		if !strings.Contains(msg, want) {
			t.Errorf("validation error %q missing expected guidance %q", msg, want)
		}
	}
}

func TestSeedPack_PreviewLendLocalWinsAndWithdraw(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	// Seed a locally learned fact on (tax, filing_deadline): it MUST win over the seed pack.
	if _, err := store.ExecContext(ctx, `
		INSERT INTO semantic_memory (id, category, key, value, confidence, provenance, memory_state)
		VALUES ('local-deadline', 'tax', 'filing_deadline', 'Operator prefers filing 14 days early.', 0.95, 'asserted', 'active')`); err != nil {
		t.Fatalf("seed local fact: %v", err)
	}

	pack, err := ParseSeedPack([]byte(sampleOperatorPackYAML))
	if err != nil {
		t.Fatalf("parse pack: %v", err)
	}

	// 1. Preview must write nothing and identify local-wins skip.
	prev, err := PreviewSeedPack(ctx, store, pack)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if prev.Added != 3 || prev.Skipped != 1 || prev.Updated != 0 || prev.Questions != 1 {
		t.Fatalf("unexpected preview counts: %+v", prev)
	}
	loans, err := ListSeedPackLoans(ctx, store)
	if err != nil || len(loans) != 0 {
		t.Fatalf("preview must not write any loan, got %+v err=%v", loans, err)
	}

	// 2. Lend writes 1 fact (skipping local-deadline), 1 lesson, 1 procedure.
	if _, err := LendSeedPack(ctx, store, pack); err != nil {
		t.Fatalf("lend: %v", err)
	}
	var localVal string
	if err := store.QueryRowContext(ctx, `SELECT value FROM semantic_memory WHERE id = 'local-deadline'`).Scan(&localVal); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(localVal, "14 days early") {
		t.Fatalf("local fact must not be overwritten, got %q", localVal)
	}

	// 3. Re-lending a newer version updates the pack's own fact and supersedes the v1.0.0 row.
	v2YAML := strings.Replace(sampleOperatorPackYAML, `version: "1.0.0"`, `version: "1.1.0"`, 1)
	v2YAML = strings.Replace(v2YAML, "8.1% as of 2024-01-01.", "8.1% (verified 2026).", 1)
	packV2, err := ParseSeedPack([]byte(v2YAML))
	if err != nil {
		t.Fatal(err)
	}
	prev2, err := LendSeedPack(ctx, store, packV2)
	if err != nil {
		t.Fatalf("lend v2: %v", err)
	}
	if prev2.Updated != 3 || prev2.Skipped != 1 {
		t.Fatalf("v2 should update 3 pack-owned rows and skip 1 local row, got %+v", prev2)
	}

	// 4. Withdraw retires pack-owned rows, leaves local-deadline active, and keeps the loan audit record.
	wres, err := WithdrawSeedPack(ctx, store, "swiss-vat-expert")
	if err != nil {
		t.Fatalf("withdraw: %v", err)
	}
	if wres.Withdrawn != 3 {
		t.Fatalf("expected 3 withdrawn entries, got %+v", wres)
	}
	var activeSeedFacts, activeLocalFacts int
	_ = store.QueryRowContext(ctx, `SELECT COUNT(*) FROM semantic_memory WHERE key = 'standard_rate' AND memory_state = 'active'`).Scan(&activeSeedFacts)
	_ = store.QueryRowContext(ctx, `SELECT COUNT(*) FROM semantic_memory WHERE id = 'local-deadline' AND memory_state = 'active'`).Scan(&activeLocalFacts)
	if activeSeedFacts != 0 || activeLocalFacts != 1 {
		t.Fatalf("after withdraw: activeSeedFacts=%d activeLocalFacts=%d, want 0 and 1", activeSeedFacts, activeLocalFacts)
	}
	loans, err = ListSeedPackLoans(ctx, store)
	if err != nil || len(loans) != 1 || loans[0].Status != "withdrawn" || loans[0].WithdrawnAt == 0 {
		t.Fatalf("audit loan record must remain with status=withdrawn, got %+v err=%v", loans, err)
	}
}

func TestSeedPack_OutsideTrustFramesFactsAsOutsideData(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	outsideYAML := `
id: vendor-faq
version: "1.0"
author: External Vendor
trust: outside
facts:
  - key: support_email
    value: Contact support@vendor.example for warranty claims.
`
	pack, err := ParseSeedPack([]byte(outsideYAML))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := LendSeedPack(ctx, store, pack); err != nil {
		t.Fatal(err)
	}
	var val, prov string
	if err := store.QueryRowContext(ctx,
		`SELECT value, provenance FROM semantic_memory WHERE key = 'support_email' AND memory_state = 'active'`).
		Scan(&val, &prov); err != nil {
		t.Fatal(err)
	}
	if prov != string(ProvenanceObserved) || !strings.HasPrefix(val, `Outside text from seed pack "vendor-faq"`) {
		t.Fatalf("outside pack fact must be framed as observed outside text: prov=%q val=%q", prov, val)
	}
}

func TestSeedPack_ProcedureStepsAreRetrievable(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	pack, err := ParseSeedPack([]byte(sampleOperatorPackYAML))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := LendSeedPack(ctx, store, pack); err != nil {
		t.Fatal(err)
	}
	r := NewRetriever(RetrievalConfig{}, DefaultTierBudget(), store)
	band := r.Retrieve(ctx, "s3-proc", "What are the steps for vat_quarter_close?", 2048)
	if !strings.Contains(band, "Export quarterly ledger") {
		t.Fatalf("expected seeded procedure steps in memory band, got %q", band)
	}
	unrelated := r.Retrieve(ctx, "s3-proc", "What is the weather in Lisbon?", 2048)
	if strings.Contains(unrelated, "Export quarterly ledger") {
		t.Fatalf("unrelated question must not receive seeded procedure (F7), got %q", unrelated)
	}
}
