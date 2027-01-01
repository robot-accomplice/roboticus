package api

import (
	"context"
	"encoding/json"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/routingview"
	"roboticus/internal/testutil"
)

// KOP-437: the dashboard's Apply sent the profile inside config.patch, so it landed in
// roboticus.toml where no router read it. routing.profile.set writes the DB profile the router
// loads, applies it live, and the routing diagnostics the dashboard renders report it back.
func TestRoutingProfileSetControl_PersistsAppliesAndReportsBack(t *testing.T) {
	store := testutil.TempStore(t)
	svc, err := llm.NewService(llm.ServiceConfig{}, store)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	payload, _ := json.Marshal(ControlCommand{
		Command: controlRoutingProfileSet,
		Patch: map[string]any{
			"request_id": "r1",
			"efficacy":   0.5, "cost": 0.1, "availability": 0.1,
			"locality": 0.1, "confidence": 0.1, "speed": 0.1,
		},
	})

	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store, LLM: svc}, payload)
	if msg.Type != "routing.profile.updated" {
		t.Fatalf("response type = %q (%+v), want routing.profile.updated", msg.Type, msg.Data)
	}

	want := llm.RoutingWeights{Efficacy: 0.5, Cost: 0.1, Availability: 0.1, Locality: 0.1, Confidence: 0.1, Speed: 0.1}
	if got := svc.Router().GetRoutingWeights(); got != want {
		t.Fatalf("live router weights = %+v, want %+v", got, want)
	}
	if got, ok := llm.LoadRoutingProfile(context.Background(), store); !ok || got != want {
		t.Fatalf("persisted profile = %+v, %v; want %+v", got, ok, want)
	}

	diag := routingview.ReadDiagnostics(context.Background(), store, &core.Config{}, svc)
	reported, _ := diag["config"].(map[string]any)["profile"].(*llm.RoutingProfile)
	if reported == nil || reported.Weights() != want {
		t.Fatalf("diagnostics profile = %#v, want the persisted %+v", diag["config"].(map[string]any)["profile"], want)
	}
}

func TestRoutingProfileSetControl_RejectsNegativeWeight(t *testing.T) {
	store := testutil.TempStore(t)
	svc, err := llm.NewService(llm.ServiceConfig{}, store)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	payload, _ := json.Marshal(ControlCommand{
		Command: controlRoutingProfileSet,
		Patch:   map[string]any{"efficacy": 1, "cost": -1},
	})
	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store, LLM: svc}, payload)
	if msg.Type != "routing.profile.error" {
		t.Fatalf("response type = %q, want routing.profile.error", msg.Type)
	}
	if _, ok := llm.LoadRoutingProfile(context.Background(), store); ok {
		t.Fatal("a rejected profile was persisted")
	}
}
