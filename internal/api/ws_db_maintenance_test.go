package api

import (
	"context"
	"encoding/json"
	"testing"

	"roboticus/internal/db"
)

func TestWebSocketControl_DBMaintenanceRunsThroughStore(t *testing.T) {
	store, err := db.Open(t.TempDir() + "/maint.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	payload, err := json.Marshal(ControlCommand{
		Command: "db.maintenance.run",
		Patch:   map[string]any{"prune": true, "request_id": "t1"},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store}, payload)
	if msg.Type != "db.maintenance.completed" {
		t.Fatalf("type = %q, data = %#v", msg.Type, msg.Data)
	}
	data, ok := msg.Data.(map[string]any)
	if !ok {
		t.Fatalf("unexpected data shape: %#v", msg.Data)
	}
	if data["request_id"] != "t1" {
		t.Fatalf("request_id = %v", data["request_id"])
	}
	if _, ok := data["report"]; !ok {
		t.Fatalf("missing maintenance report in %#v", data)
	}
}

func TestWebSocketControl_DBMaintenanceFailsLoudWithoutStore(t *testing.T) {
	payload, _ := json.Marshal(ControlCommand{
		Command: "db.maintenance.run",
		Patch:   map[string]any{"request_id": "t2"},
	})
	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{}, payload)
	if msg.Type != "db.maintenance.error" {
		t.Fatalf("type = %q, want db.maintenance.error", msg.Type)
	}
}
