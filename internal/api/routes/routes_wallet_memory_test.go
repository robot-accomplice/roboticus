// Code organization: test file split by responsibility (~500-line cap).

package routes

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"roboticus/internal/db"
	"roboticus/testutil"
)

func TestGetWalletBalance(t *testing.T) {
	store := testutil.TempStore(t)
	// Create the wallet_balances table (migration 030).
	_, _ = store.ExecContext(bgCtx,
		`CREATE TABLE IF NOT EXISTS wallet_balances (
			symbol TEXT PRIMARY KEY, name TEXT NOT NULL DEFAULT '', balance REAL NOT NULL DEFAULT 0.0,
			contract TEXT NOT NULL DEFAULT '', decimals INTEGER NOT NULL DEFAULT 18,
			is_native INTEGER NOT NULL DEFAULT 0, updated_at TEXT NOT NULL DEFAULT (datetime('now')))`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO wallet_balances (symbol, name, balance, contract, decimals, is_native)
		 VALUES ('USDC', 'USD Coin', 75.0, '0x833589fCD6eDb6E08f4c7C32D4f71b54bdA02913', 6, 0)`)

	handler := GetWalletBalance(store)
	req := httptest.NewRequest("GET", "/api/wallet/balance", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	body := jsonBody(t, rec)
	balance := body["balance"].(float64)
	if balance != 75.0 {
		t.Errorf("balance = %v, want 75.0", balance)
	}
	tokens := body["tokens"].([]any)
	if len(tokens) != 1 {
		t.Errorf("tokens count = %d, want 1", len(tokens))
	}
}

func TestGetWalletBalance_Empty(t *testing.T) {
	store := testutil.TempStore(t)

	handler := GetWalletBalance(store)
	req := httptest.NewRequest("GET", "/api/wallet/balance", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	body := jsonBody(t, rec)
	if body["currency"] != "USDC" {
		t.Errorf("currency = %v", body["currency"])
	}
}

func TestTriggerConsolidation(t *testing.T) {
	store := testutil.TempStore(t)
	_, err := store.ExecContext(bgCtx,
		`INSERT INTO episodic_memory (id, content, importance, classification, memory_state)
		 VALUES (?, ?, ?, ?, ?)`,
		db.NewID(), "remember the launch checklist", 7, "fact", "active")
	if err != nil {
		t.Fatalf("seed episodic_memory: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/memory/consolidate?force=true", nil)
	rec := httptest.NewRecorder()

	TriggerConsolidation(store).ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}

	body := jsonBody(t, rec)
	if body["ok"] != true {
		t.Fatal("expected ok=true")
	}
	report, ok := body["report"].(map[string]any)
	if !ok {
		t.Fatal("report is not an object")
	}
	if report["indexed"].(float64) == 0 {
		t.Fatal("expected consolidation to index at least one memory entry")
	}
}

func TestTriggerReindex(t *testing.T) {
	store := testutil.TempStore(t)
	// G002 fix: use binary BLOB format (Rust parity), not JSON text.
	blob := db.EmbeddingToBlob([]float32{0.12, 0.34, 0.56})
	_, err := store.ExecContext(bgCtx,
		`INSERT INTO embeddings (id, source_table, source_id, content_preview, embedding_blob, dimensions)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		db.NewID(), "semantic", db.NewID(), "launch playbook", blob, 3)
	if err != nil {
		t.Fatalf("seed embeddings: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/memory/reindex", nil)
	rec := httptest.NewRecorder()

	TriggerReindex(store).ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}

	body := jsonBody(t, rec)
	if body["ok"] != true {
		t.Fatal("expected ok=true")
	}
	if body["entry_count"].(float64) != 1 {
		t.Fatalf("entry_count = %v, want 1", body["entry_count"])
	}
	if body["built"] != false {
		t.Fatalf("built = %v, want false for a single entry", body["built"])
	}
}
