package memory

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/testutil"
)

func TestSessionSummary_PromotedOnArchival(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	sessionID := db.NewID()
	_, _ = store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, status) VALUES (?, 'test', 'active')`, sessionID)

	// Add working memory entries.
	for _, entry := range []string{"debugging auth issue", "found the bug in JWT validation", "fix deployed"} {
		_, _ = store.ExecContext(ctx,
			`INSERT INTO working_memory (id, session_id, entry_type, content, importance)
			 VALUES (?, ?, 'note', ?, 5)`,
			db.NewID(), sessionID, entry)
	}

	mgr := NewManager(DefaultConfig(), store)
	mgr.PromoteSessionSummary(ctx, sessionID)

	// Verify session summary was stored in semantic memory.
	var value string
	err := store.QueryRowContext(ctx,
		`SELECT value FROM semantic_memory WHERE category = 'session_summary' AND key = ?`, sessionID).Scan(&value)
	if err != nil {
		t.Fatalf("expected session summary, got error: %v", err)
	}
	if !strings.Contains(value, "auth") || !strings.Contains(value, "JWT") {
		t.Errorf("summary should contain key terms, got: %s", value)
	}
}

func TestSessionSummary_InjectedInNewSession(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	// Store a session summary from a "previous" session.
	_, _ = store.ExecContext(ctx,
		`INSERT INTO semantic_memory (id, category, key, value)
		 VALUES (?, 'session_summary', 'old-session', 'was debugging JWT auth bug in production')`,
		db.NewID())

	// Create a new session with no working memory.
	newSessionID := db.NewID()
	_, _ = store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, status) VALUES (?, 'test', 'active')`, newSessionID)

	retriever := NewRetriever(DefaultRetrievalConfig(), DefaultTierBudget(), store)
	result := retriever.retrieveWorkingMemory(ctx, newSessionID, "", 500)

	if !strings.Contains(result, "Previously:") {
		t.Errorf("new session with empty working memory should inject 'Previously:', got: %q", result)
	}
	if !strings.Contains(result, "JWT") {
		t.Errorf("previously line should contain summary content, got: %q", result)
	}
}

func TestWorkingMemoryRetrievalPrefersRelevantOlderEntries(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	sessionID := db.NewID()
	_, _ = store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, status) VALUES (?, 'test', 'active')`, sessionID)

	entries := []string{
		"Count: 37 markdown files. Method: glob_files under /Users/operator/code/roboticus/docs.",
		"Release roadmap files found: plans/v1.0.5-roadmap.md, plans/v1.0.6-roadmap.md, plans/v1.0.7-behavior-hardening-roadmap.md.",
		"By the way answer: ROVER is Retrieve, Orient, Validate, Execute, Reflect.",
		"READY",
		"Generic closing remark with no useful continuity facts.",
	}
	for _, entry := range entries {
		_, _ = store.ExecContext(ctx,
			`INSERT INTO working_memory (id, session_id, entry_type, content, importance)
			 VALUES (?, ?, 'turn_summary', ?, 3)`,
			db.NewID(), sessionID, entry)
	}

	retriever := NewRetriever(DefaultRetrievalConfig(), DefaultTierBudget(), store)
	result := retriever.retrieveWorkingMemory(ctx, sessionID,
		"Return to the original topic and include docs filesystem tool-backed facts and roadmap files.",
		120)

	if !strings.Contains(result, "37 markdown files") {
		t.Fatalf("relevant older docs count was crowded out: %q", result)
	}
	if !strings.Contains(result, "roadmap") {
		t.Fatalf("relevant older roadmap fact was crowded out: %q", result)
	}
}

func TestEmbeddingClassification_Fallback(t *testing.T) {
	// Without embedClient, keyword classification should work unchanged.
	// "create" without social keywords → TurnCreative.
	msgs := []llm.Message{
		{Role: "user", Content: "create a poem about stars and galaxies"},
	}
	turnType := classifyTurn(msgs)
	if turnType != TurnCreative {
		t.Errorf("keyword classification: expected TurnCreative, got %v", turnType)
	}
}

// These two tests logged their outcome and returned. Both are named for a CLASSIFICATION and neither
// asserted one: the financial case did `t.Logf("expected TurnFinancial, got %v")` on failure, and the
// threshold case ended with `_ = ok`. They ran the classifier and reported nothing.
//
// The reason they were written that way is real: with the n-gram fallback embedder (no provider),
// similarity is a hashing artefact and no specific classification can be demanded. The honest fix is
// therefore NOT to assert a turn type -- it is to assert the CONTRACT that holds regardless of
// embedder quality, which is what the code actually guarantees:
//
//	ok=false must mean the type is unusable, and the caller must not act on it.
//
// That is the property IngestTurn depends on: it only overrides the keyword classification when ok
// is true. A classifier that returned ok=true with a garbage type, or ok=false alongside a
// confident-looking type, would break the caller in a way neither original test could see.
func TestClassifyTurnWithEmbeddings_OkIsAuthoritative(t *testing.T) {
	ec := llm.NewEmbeddingClient(nil) // n-gram fallback: similarity is a hashing artefact
	ctx := context.Background()

	for _, text := range []string{
		"wire $500 to the vendor account for the invoice payment",
		"x y z",
		"",
		"deploy the billing service to production",
	} {
		turnType, ok := classifyTurnWithEmbeddings(ctx, ec, text)
		if !ok && turnType != TurnReasoning {
			// ok=false must come back with the SAFE placeholder. A caller that reads the type
			// without checking ok -- and IngestTurn is one guard away from being that caller --
			// would otherwise act on a confident-looking verdict the classifier disowned. Returning
			// TurnFinancial here would gate financial handling on a hashing artefact.
			t.Errorf("classify(%q) reported ok=false but returned %v rather than the safe default %v", text, turnType, TurnReasoning)
		}
		if ok && !knownTurnType(turnType) {
			t.Errorf("classify(%q) reported ok=true with an unrecognised turn type %v", text, turnType)
		}
	}
}

// Empty input cannot be classified, and must say so rather than returning a confident default.
func TestClassifyTurnWithEmbeddings_EmptyInputIsNotClassified(t *testing.T) {
	ec := llm.NewEmbeddingClient(nil)
	if _, ok := classifyTurnWithEmbeddings(context.Background(), ec, ""); ok {
		t.Error("empty text was classified with a usable verdict; there is nothing to classify")
	}
}

// knownTurnType reports whether t is one of the defined classifications. A usable verdict naming a
// type nothing handles is the same as no verdict, but it reads as one.
func knownTurnType(tt TurnType) bool {
	switch tt {
	case TurnReasoning, TurnToolUse, TurnFinancial, TurnSocial, TurnCreative:
		return true
	}
	return false
}
