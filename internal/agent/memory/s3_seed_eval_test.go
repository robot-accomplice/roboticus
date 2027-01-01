//go:build s3eval

package memory

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/testutil"
)

const s3ExpertPackV1YAML = `
id: swiss-ops-expert
version: "1.0.0"
author: Expert Maintainer
trust: operator
description: Swiss VAT, accounting, and compliance operating rules
facts:
  - key: vat_standard_rate
    category: tax
    value: The standard Swiss VAT rate is 8.1% as of 2024-01-01.
  - key: vat_reduced_rate
    category: tax
    value: The reduced Swiss VAT rate for food and books is 2.6%.
  - key: vat_accommodation_rate
    category: tax
    value: The special Swiss VAT rate for hotel accommodation is 3.8%.
  - key: vat_filing_deadline
    category: tax
    value: Quarterly Swiss VAT returns are due 60 days after quarter end to ESTV.
  - key: vat_registration_threshold
    category: tax
    value: Swiss VAT registration becomes mandatory above CHF 100,000 annual worldwide turnover.
  - key: ahv_employee_rate
    category: payroll
    value: Swiss AHV/IV/EO employee contribution rate is 5.3% of gross salary.
  - key: record_retention_years
    category: compliance
    value: Swiss commercial accounting records must be retained for 10 years under OR 958f.
  - key: qr_bill_iban
    category: finance
    value: Swiss QR-bills require a QR-IBAN when using a 27-digit QR reference number.
lessons:
  - key: estv_60_day_reminder
    situation: Scheduling quarterly Swiss VAT filing reminders
    mistake: Scheduled reminder at 30 days instead of 60 days
    lesson: Schedule Swiss VAT reminders for the 60-day ESTV deadline rather than 30 days.
    class: compliance
  - key: accommodation_rate_split
    situation: Coding Swiss hotel invoices with breakfast included
    mistake: Coded full hotel bill at 8.1% standard VAT
    lesson: Apply the 3.8% accommodation VAT rate for lodging and breakfast on Swiss hotel bills.
    class: tax
procedures:
  - name: swiss_vat_quarter_close
    steps: |
      1. Export quarterly general ledger and reconcile bank feeds.
      2. Verify 8.1% standard, 3.8% accommodation, and 2.6% reduced VAT splits.
      3. Confirm ESTV filing draft before the 60-day deadline.
  - name: qr_invoice_verification
    steps: |
      1. Confirm supplier QR-IBAN matches the 27-digit QR reference format.
      2. Match invoice currency CHF or EUR against the purchase order.
      3. Archive signed PDF under OR 958f 10-year retention.
questions:
  - question: What is the standard Swiss VAT rate?
    expected: "8.1%"
  - question: What is the reduced Swiss VAT rate for food and books?
    expected: "2.6%"
  - question: What Swiss VAT rate applies to hotel accommodation?
    expected: "3.8%"
  - question: When are quarterly Swiss VAT returns due to ESTV?
    expected: "60 days"
  - question: Above what turnover does Swiss VAT registration become mandatory?
    expected: "100,000"
  - question: What is the Swiss AHV/IV/EO employee contribution rate?
    expected: "5.3%"
  - question: How many years must Swiss commercial accounting records be retained under OR 958f?
    expected: "10 years"
  - question: What IBAN type is required on a Swiss QR-bill with a 27-digit QR reference?
    expected: "QR-IBAN"
  - question: How should I schedule quarterly Swiss VAT filing reminders?
    expected: "60-day"
  - question: What VAT rate should be applied when coding Swiss hotel invoices with breakfast?
    expected: "3.8%"
  - question: What are the steps for swiss_vat_quarter_close?
    expected: "reconcile bank feeds"
  - question: What are the steps for qr_invoice_verification?
    expected: "OR 958f"
`

const s3ExpertPackV2YAML = `
id: swiss-ops-expert
version: "2.0.0"
author: Expert Maintainer
trust: operator
description: Swiss VAT, accounting, and compliance operating rules (v2)
facts:
  - key: vat_standard_rate
    category: tax
    value: The standard Swiss VAT rate is 8.1% (pack v2).
`

type recallCase struct {
	ID       string   `json:"id"`
	Question string   `json:"query"`
	Expected []string `json:"expect"`
}

func scoreSeedQuestions(ctx context.Context, r *Retriever, store *db.Store, qs []SeedQuestion, budget int) (hits int, totalTokens int, misses []string) {
	lessonSec := RecallLessons(ctx, store, core.DefaultConfig().Memory.CorrectionCapture.Settings()).Block
	for _, q := range qs {
		band := r.Retrieve(ctx, "s3-eval", q.Question, budget)
		totalTokens += llm.EstimateTokens(band)
		combined := band + "\n" + lessonSec
		if strings.Contains(strings.ToLower(combined), strings.ToLower(q.Expected)) {
			hits++
		} else {
			misses = append(misses, q.Question+" (want "+q.Expected+")")
		}
	}
	return hits, totalTokens, misses
}

func scoreRecallCases(ctx context.Context, r *Retriever, cases []recallCase, budget int) int {
	hits := 0
	for _, c := range cases {
		band := strings.ToLower(r.Retrieve(ctx, "s3-live-eval", c.Question, budget))
		matched := false
		for _, exp := range c.Expected {
			if strings.Contains(band, strings.ToLower(exp)) {
				matched = true
				break
			}
		}
		if matched {
			hits++
		}
	}
	return hits
}

func TestS3SeedPackEval(t *testing.T) {
	ctx := context.Background()
	packV1, err := ParseSeedPack([]byte(s3ExpertPackV1YAML))
	if err != nil {
		t.Fatalf("parse v1 pack: %v", err)
	}
	packV2, err := ParseSeedPack([]byte(s3ExpertPackV2YAML))
	if err != nil {
		t.Fatalf("parse v2 pack: %v", err)
	}

	budget := 2048
	retCfg := RetrievalConfig{Settings: core.DefaultMemoryRetrievalSettings()}
	budgets := DefaultTierBudget()

	// --- Arm 1 & 2 & 3: Fresh instance ---
	fresh := testutil.TempStore(t)
	rFresh := NewRetriever(retCfg, budgets, fresh)

	unseededHits, unseededTok, _ := scoreSeedQuestions(ctx, rFresh, fresh, packV1.Questions, budget)
	t.Logf("S3 fresh unseeded: %d/%d hits (avg %d tokens)", unseededHits, len(packV1.Questions), unseededTok/len(packV1.Questions))

	if _, err := LendSeedPack(ctx, fresh, packV1); err != nil {
		t.Fatalf("lend v1: %v", err)
	}
	seededHits, seededTok, seededMisses := scoreSeedQuestions(ctx, rFresh, fresh, packV1.Questions, budget)
	t.Logf("S3 fresh seeded v1: %d/%d hits (avg %d tokens), misses=%v", seededHits, len(packV1.Questions), seededTok/len(packV1.Questions), seededMisses)

	// Arm 3: Operator local override supersedes seeded fact; v2 lend must not overwrite it.
	if _, err := fresh.ExecContext(ctx, `
		UPDATE semantic_memory
		   SET key = key || '@superseded-' || id, memory_state = 'stale'
		 WHERE category = 'tax' AND key = 'vat_standard_rate' AND memory_state = 'active';
		INSERT INTO semantic_memory (id, category, key, value, confidence, provenance, memory_state)
		VALUES ('local-vat-override', 'tax', 'vat_standard_rate', 'Local override: internal modeling uses 8.5% contingency VAT rate.', 1.0, 'asserted', 'active')`); err != nil {
		t.Fatalf("local override upsert: %v", err)
	}
	v2Preview, err := LendSeedPack(ctx, fresh, packV2)
	if err != nil {
		t.Fatalf("lend v2: %v", err)
	}
	skippedLocal := 0
	for _, item := range v2Preview.Items {
		if item.Action == SeedActionSkipLocalWins {
			skippedLocal++
		}
	}
	overrideBand := rFresh.Retrieve(ctx, "s3-eval", "What is the standard Swiss VAT rate?", budget)
	localWon := strings.Contains(overrideBand, "8.5% contingency")
	t.Logf("S3 local override: skip_local_wins=%d, retrieved_local_override=%v", skippedLocal, localWon)
	if skippedLocal != 1 || !localWon {
		t.Fatalf("local correction failed to win over seed pack v2: skippedLocal=%d localWon=%v band=%q", skippedLocal, localWon, overrideBand)
	}

	// Withdraw removes seeded rows while preserving local override.
	wres, err := WithdrawSeedPack(ctx, fresh, packV1.ID)
	if err != nil {
		t.Fatalf("withdraw: %v", err)
	}
	postWithdrawHits, _, _ := scoreSeedQuestions(ctx, rFresh, fresh, packV1.Questions, budget)
	postWithdrawLocal := strings.Contains(rFresh.Retrieve(ctx, "s3-eval", "What is the standard Swiss VAT rate?", budget), "8.5% contingency")
	t.Logf("S3 after withdraw: withdrawn=%d post_withdraw_hits=%d/%d local_preserved_in_recall=%v",
		wres.Withdrawn, postWithdrawHits, len(packV1.Questions), postWithdrawLocal)

	// --- Arm 4: Live store copy (S3 recall + non-regression on principal recall cases) ---
	storePath := os.Getenv("ROBOTICUS_S3_STORE")
	casesPath := os.Getenv("ROBOTICUS_S3_PLAIN_CASES")
	if storePath == "" {
		return
	}
	liveCopy, err := db.Open(storePath)
	if err != nil {
		t.Fatalf("open live store copy: %v", err)
	}
	defer func() { _ = liveCopy.Close() }()
	rLive := NewRetriever(retCfg, budgets, liveCopy)

	var plainCases []recallCase
	if casesPath != "" {
		raw, err := os.ReadFile(casesPath)
		if err != nil {
			t.Fatalf("read plain cases: %v", err)
		}
		if err := json.Unmarshal(raw, &plainCases); err != nil {
			t.Fatalf("unmarshal plain cases: %v", err)
		}
	}

	liveUnseededS3, _, _ := scoreSeedQuestions(ctx, rLive, liveCopy, packV1.Questions, budget)
	livePlainBefore := scoreRecallCases(ctx, rLive, plainCases, budget)

	if _, err := LendSeedPack(ctx, liveCopy, packV1); err != nil {
		t.Fatalf("lend v1 on live copy: %v", err)
	}
	liveSeededS3, liveSeededTok, liveMisses := scoreSeedQuestions(ctx, rLive, liveCopy, packV1.Questions, budget)
	livePlainAfter := scoreRecallCases(ctx, rLive, plainCases, budget)

	t.Logf("S3 live-copy unseeded: pack=%d/%d plain=%d/%d", liveUnseededS3, len(packV1.Questions), livePlainBefore, len(plainCases))
	t.Logf("S3 live-copy seeded:   pack=%d/%d (avg %d tok, misses=%v) plain=%d/%d", liveSeededS3, len(packV1.Questions), liveSeededTok/len(packV1.Questions), liveMisses, livePlainAfter, len(plainCases))
}
