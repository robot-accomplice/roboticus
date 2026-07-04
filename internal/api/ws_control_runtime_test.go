package api

import (
	"context"
	"encoding/json"
	"testing"
)

// The quiesce control command must invoke the wired QuiesceRuntimeForUpgrade and
// return the set of sidecars it stopped, so `upgrade all` knows the daemon
// released the mapped files before it extracts.
func TestWebSocketControl_RuntimeQuiesceInvokesDepAndReturnsQuiesced(t *testing.T) {
	called := false
	deps := WSHandlerDeps{
		QuiesceRuntimeForUpgrade: func(ctx context.Context) []string {
			called = true
			return []string{"embedder"}
		},
	}
	payload, err := json.Marshal(ControlCommand{
		Command: controlRuntimeQuiesce,
		Patch:   map[string]any{"request_id": "r-q"},
	})
	if err != nil {
		t.Fatal(err)
	}

	msg := handleWebSocketControl(context.Background(), deps, payload)

	if !called {
		t.Fatal("quiesce handler must invoke QuiesceRuntimeForUpgrade")
	}
	if msg.Type != "runtime.sidecars.quiesce.response" {
		t.Fatalf("type = %q data=%#v", msg.Type, msg.Data)
	}
	data := msg.Data.(map[string]any)
	if data["request_id"] != "r-q" {
		t.Fatalf("request_id must be echoed: %#v", data)
	}
	quiesced, ok := data["quiesced"].([]string)
	if !ok || len(quiesced) != 1 || quiesced[0] != "embedder" {
		t.Fatalf("quiesced set must be returned: %#v", data)
	}
}

// Resume must invoke the wired ResumeRuntimeForUpgrade.
func TestWebSocketControl_RuntimeResumeInvokesDep(t *testing.T) {
	resumed := false
	deps := WSHandlerDeps{ResumeRuntimeForUpgrade: func() { resumed = true }}
	payload, err := json.Marshal(ControlCommand{
		Command: controlRuntimeResume,
		Patch:   map[string]any{"request_id": "r-r"},
	})
	if err != nil {
		t.Fatal(err)
	}

	msg := handleWebSocketControl(context.Background(), deps, payload)

	if !resumed {
		t.Fatal("resume handler must invoke ResumeRuntimeForUpgrade")
	}
	if msg.Type != "runtime.sidecars.resume.response" {
		t.Fatalf("type = %q", msg.Type)
	}
}

// A daemon that does not wire the capability (nil dep) must return a structured
// error, not panic, so an older/degraded daemon fails the control call cleanly
// and the CLI falls back to a direct extract.
func TestWebSocketControl_RuntimeQuiesceUnavailableWhenDepNil(t *testing.T) {
	payload, err := json.Marshal(ControlCommand{
		Command: controlRuntimeQuiesce,
		Patch:   map[string]any{"request_id": "r-q"},
	})
	if err != nil {
		t.Fatal(err)
	}

	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{}, payload)

	if msg.Type != "runtime.sidecars.quiesce.error" {
		t.Fatalf("nil dep must error, got type %q", msg.Type)
	}
}
