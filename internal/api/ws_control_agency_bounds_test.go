package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

func TestWebSocketControl_AgencyBoundsAndIdeaDecision(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	_, err := db.NewInspirationRepository(store).InsertIdea(ctx, db.InspirationIdeaRow{
		ID:           "idea-ws-1",
		Title:        "Confirm airport transfer",
		Rationale:    "Flight leaves Sunday 14:20.",
		NextStep:     "Offer to schedule a taxi pickup.",
		EvidenceRefs: []string{"semantic_memory:fact-1"},
		DedupHash:    "hash-ws-1",
		Model:        "test-model",
	})
	if err != nil {
		t.Fatal(err)
	}

	cfg := core.DefaultConfig()
	deps := WSHandlerDeps{Store: store, Config: &cfg}

	// 1. Save questionnaire answers.
	savePayload, _ := json.Marshal(ControlCommand{
		Command: controlAgencyBoundsSave,
		Patch: map[string]any{
			"request_id": "r-save",
			"answers": map[string]any{
				"booking_cancelled": "propose_only",
				"proactive_ideas":   "propose_only",
			},
		},
	})
	saveMsg := handleWebSocketControl(ctx, deps, savePayload)
	if saveMsg.Type != "agency.bounds.save.response" {
		t.Fatalf("save type = %q, data = %#v", saveMsg.Type, saveMsg.Data)
	}

	// 2. Reject safety-floor bypass ("alone" on financial_or_sensitive).
	badSave, _ := json.Marshal(ControlCommand{
		Command: controlAgencyBoundsSave,
		Patch: map[string]any{
			"request_id": "r-bad",
			"answers":    map[string]any{"financial_or_sensitive": "alone"},
		},
	})
	if badMsg := handleWebSocketControl(ctx, deps, badSave); badMsg.Type != "agency.bounds.save.error" {
		t.Fatalf("expected error for safety-floor bypass, got %q", badMsg.Type)
	}

	// 3. Accept the pending inspiration proposal and verify acceptance rate updates.
	decidePayload, _ := json.Marshal(ControlCommand{
		Command: controlAgencyIdeaDecide,
		Patch:   map[string]any{"request_id": "r-dec", "id": "idea-ws-1", "decision": "accepted"},
	})
	decMsg := handleWebSocketControl(ctx, deps, decidePayload)
	if decMsg.Type != "agency.idea.decide.response" {
		t.Fatalf("decide type = %q, data = %#v", decMsg.Type, decMsg.Data)
	}

	// 4. Snapshot reflects saved bounds and 100% acceptance rate (1 accepted, 0 rejected).
	snapPayload, _ := json.Marshal(ControlCommand{
		Command: controlAgencyBoundsSnapshot,
		Patch:   map[string]any{"request_id": "r-snap"},
	})
	snapMsg := handleWebSocketControl(ctx, deps, snapPayload)
	if snapMsg.Type != "agency.bounds.snapshot.response" {
		t.Fatalf("snap type = %q, data = %#v", snapMsg.Type, snapMsg.Data)
	}
	data := snapMsg.Data.(map[string]any)
	stats := data["stats"].(core.AgencyProposalStats)
	if stats.Accepted != 1 || stats.Pending != 0 || stats.AcceptanceRate != 1.0 {
		t.Fatalf("unexpected stats: %+v", stats)
	}

	// 5. Pending conversational rule proposals appear in the snapshot and can be confirmed via WS.
	if _, err := db.NewAgencyRuleProposalsRepository(store).InsertProposal(ctx, db.AgencyRuleProposal{
		ID:          "rule-ws-12345678",
		MessageID:   "msg-1",
		SessionID:   "s1",
		Quote:       "Ask me before changing bookings",
		ScenarioID:  "booking_cancelled",
		ActionClass: "booking_change",
		Posture:     "confirm",
		Rationale:   "Operator preference",
	}); err != nil {
		t.Fatal(err)
	}
	snapMsg2 := handleWebSocketControl(ctx, deps, snapPayload)
	data2 := snapMsg2.Data.(map[string]any)
	rawRules, _ := json.Marshal(data2["rule_proposals"])
	if !strings.Contains(string(rawRules), "rule-ws-12345678") {
		t.Fatalf("expected rule_proposals in snapshot, got %s", string(rawRules))
	}
	ansPayload, _ := json.Marshal(ControlCommand{
		Command: controlAgencyRuleAnswer,
		Patch:   map[string]any{"request_id": "r-ans", "id": "rule-ws-12345678", "answer": "confirm"},
	})
	if ansMsg := handleWebSocketControl(ctx, deps, ansPayload); ansMsg.Type != "agency.rule.answer.response" {
		t.Fatalf("rule answer type = %q, data = %#v", ansMsg.Type, ansMsg.Data)
	}
}
