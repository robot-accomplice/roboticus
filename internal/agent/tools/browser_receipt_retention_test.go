package tools

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// RCA-2: receipt retention is config-driven, not a hardcoded ~4-day window. 0 -> default; a positive
// count keeps the newest N; a negative count disables pruning (operator keeps every audit receipt).
func TestPruneReceipts_ConfigDriven(t *testing.T) {
	write := func(dir string, n int) {
		for i := 0; i < n; i++ {
			p := filepath.Join(dir, "receipt-"+time.Duration(i).String()+".png")
			if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			// Stagger mod times so "newest N" is deterministic.
			mt := time.Now().Add(time.Duration(i) * time.Second)
			_ = os.Chtimes(p, mt, mt)
		}
	}
	count := func(dir string) int {
		e, _ := os.ReadDir(dir)
		n := 0
		for _, f := range e {
			if filepath.Ext(f.Name()) == ".png" {
				n++
			}
		}
		return n
	}

	t.Run("positive bound keeps newest N", func(t *testing.T) {
		dir := t.TempDir()
		write(dir, 10)
		pruneReceipts(dir, 3)
		if got := count(dir); got != 3 {
			t.Errorf("kept %d receipts, want 3", got)
		}
	})
	t.Run("zero uses default (keeps all below default)", func(t *testing.T) {
		dir := t.TempDir()
		write(dir, 5)
		pruneReceipts(dir, 0)
		if got := count(dir); got != 5 {
			t.Errorf("kept %d, want 5 (below DefaultReceiptRetentionMaxCount=%d)", got, DefaultReceiptRetentionMaxCount)
		}
	})
	t.Run("negative disables pruning", func(t *testing.T) {
		dir := t.TempDir()
		write(dir, 400) // above the default; a negative bound must still keep them all
		pruneReceipts(dir, -1)
		if got := count(dir); got != 400 {
			t.Errorf("kept %d, want 400 (pruning disabled)", got)
		}
	})
}

// RCA-1: a click's durable output must identify WHAT was clicked and WHERE it led, so a reassigned
// ref is not the only handle an RCA has. describeClickAudit renders the structured audit into that
// suffix; empty audit yields nothing (no panic, no noise).
func TestDescribeClickAudit(t *testing.T) {
	data, _ := json.Marshal(map[string]any{
		"element": "button#apply", "label": "Quick submit", "post_click_url": "https://listings.example/submit/step2",
	})
	got := describeClickAudit(data)
	for _, want := range []string{"button#apply", "Quick submit", "step2"} {
		if !strings.Contains(got, want) {
			t.Errorf("describeClickAudit = %q, missing %q", got, want)
		}
	}
	if describeClickAudit(nil) != "" {
		t.Error("empty audit must render empty suffix")
	}
}
