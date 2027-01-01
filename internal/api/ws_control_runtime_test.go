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

func TestWebSocketControl_VisionFaceListAndForget(t *testing.T) {
	faces := []KnownFaceSummary{
		{Name: "Jon", SampleCount: 4, Thumbnail: "data:image/jpeg;base64,abc"},
		{Name: "Mimi", SampleCount: 2},
	}
	deps := WSHandlerDeps{
		ListFaces: func() []KnownFaceSummary {
			out := make([]KnownFaceSummary, len(faces))
			copy(out, faces)
			return out
		},
		ForgetFace: func(name string) (bool, error) {
			for i, f := range faces {
				if f.Name == name {
					faces = append(faces[:i], faces[i+1:]...)
					return true, nil
				}
			}
			return false, nil
		},
	}

	listPayload, err := json.Marshal(ControlCommand{
		Command: controlVisionFaceList,
		Patch:   map[string]any{"request_id": "vis-list-1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	listMsg := handleWebSocketControl(context.Background(), deps, listPayload)
	if listMsg.Type != "vision.face.list.response" {
		t.Fatalf("list type = %q data=%#v", listMsg.Type, listMsg.Data)
	}
	listData := listMsg.Data.(map[string]any)
	gotList, ok := listData["faces"].([]KnownFaceSummary)
	if !ok || len(gotList) != 2 || gotList[0].Thumbnail == "" {
		t.Fatalf("expected 2 faces with thumbnail preserved, got %#v", listData["faces"])
	}

	forgetPayload, err := json.Marshal(ControlCommand{
		Command: controlVisionFaceForget,
		Patch:   map[string]any{"request_id": "vis-forget-1", "name": "Mimi"},
	})
	if err != nil {
		t.Fatal(err)
	}
	forgetMsg := handleWebSocketControl(context.Background(), deps, forgetPayload)
	if forgetMsg.Type != "vision.face.forget.response" {
		t.Fatalf("forget type = %q data=%#v", forgetMsg.Type, forgetMsg.Data)
	}
	forgetData := forgetMsg.Data.(map[string]any)
	if forgetData["removed"] != true {
		t.Fatalf("expected removed=true, got %#v", forgetData)
	}
	remaining, ok := forgetData["faces"].([]KnownFaceSummary)
	if !ok || len(remaining) != 1 || remaining[0].Name != "Jon" {
		t.Fatalf("expected only Jon remaining, got %#v", forgetData["faces"])
	}

	badPayload, _ := json.Marshal(ControlCommand{
		Command: controlVisionFaceForget,
		Patch:   map[string]any{"request_id": "vis-forget-2", "name": "   "},
	})
	badMsg := handleWebSocketControl(context.Background(), deps, badPayload)
	if badMsg.Type != "vision.face.forget.error" {
		t.Fatalf("expected error on blank name, got %q", badMsg.Type)
	}
}
