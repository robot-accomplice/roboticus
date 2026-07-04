package api

import (
	"context"
	"encoding/json"
	"testing"

	"roboticus/internal/db"
)

// The memory.clusters.list control returns the persisted clusters (largest first) for the
// dashboard, through the real dispatch switch with request_id correlation.
func TestWebSocketControl_MemoryClustersList(t *testing.T) {
	store, err := db.Open(t.TempDir() + "/clusters.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()

	// Persist two clusters via the repo (the shape the clustering pass writes).
	if err := store.ReplaceMemoryClusters(ctx,
		[]db.ClusterRecord{
			{ID: "c000", Label: "billing", Size: 5, Centroid: []float32{1, 0}},
			{ID: "c001", Label: "weather", Size: 2, Centroid: []float32{0, 1}},
		}, nil); err != nil {
		t.Fatalf("seed clusters: %v", err)
	}

	payload, _ := json.Marshal(ControlCommand{Command: "memory.clusters.list", Patch: map[string]any{"request_id": "r1"}})
	msg := handleWebSocketControl(ctx, WSHandlerDeps{Store: store}, payload)
	if msg.Type != "memory.clusters.list.response" {
		t.Fatalf("type = %q, data = %#v", msg.Type, msg.Data)
	}
	data, _ := msg.Data.(map[string]any)
	if data["request_id"] != "r1" {
		t.Fatalf("request_id not echoed: %#v", data)
	}
	clusters, _ := data["clusters"].([]map[string]any)
	if len(clusters) != 2 || clusters[0]["label"] != "billing" || clusters[0]["size"] != 5 {
		t.Fatalf("clusters (largest first) = %#v", clusters)
	}
}
