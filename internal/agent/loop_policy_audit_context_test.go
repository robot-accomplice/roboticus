package agent

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"roboticus/internal/agent/policy"
	"roboticus/internal/core"
	"roboticus/internal/db"
)

func TestRecordPolicyDecision_PersistsAuthorityContextJSON(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "policy_audit.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = store.Close() }()

	loop := &Loop{store: store}
	sess := &Session{
		ID:        "sess-audit-1",
		Channel:   "telegram",
		Authority: core.AuthorityExternal,
		SecurityClaim: &core.SecurityClaim{
			Authority:        core.AuthorityExternal,
			Ceiling:          core.AuthorityExternal,
			Sources:          []core.ClaimSource{core.ClaimSourceAnonymous},
			ThreatDowngraded: true,
		},
	}

	ctx := core.WithTurnID(context.Background(), "turn-audit-1")
	loop.recordPolicyDecision(ctx, sess, "write_file", policy.DecisionResult{
		Allowed: false,
		Rule:    "authority",
		Reason:  "caution tools require peer authority",
	})

	rows, err := db.NewPolicyRepository(store).ListByTurn(ctx, "turn-audit-1")
	if err != nil {
		t.Fatalf("ListByTurn: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("expected 1 policy_decisions row, got %d", len(rows))
	}
	if rows[0].ContextJSON == "" {
		t.Fatal("expected non-empty context_json on policy_decisions row")
	}

	var decoded policyDecisionAuditContext
	if err := json.Unmarshal([]byte(rows[0].ContextJSON), &decoded); err != nil {
		t.Fatalf("unmarshal context_json: %v", err)
	}
	if decoded.Channel != "telegram" || decoded.Authority != "external" || !decoded.ThreatDowngraded || len(decoded.ClaimSources) != 1 {
		t.Fatalf("unexpected decoded context_json: %+v", decoded)
	}
}
