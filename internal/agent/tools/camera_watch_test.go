package tools

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/camera"
)

type watchTestProvider struct{}

func (watchTestProvider) Name() string { return "stub" }
func (watchTestProvider) Capture(_ context.Context, _ camera.CaptureRequest) (*camera.Frame, error) {
	return &camera.Frame{Data: []byte{0xff, 0xd8}, ContentType: "image/jpeg", Provider: "stub"}, nil
}

type watchTestEval struct{}

func (watchTestEval) EvaluateFrame(_ context.Context, _ string, _ *camera.CaptureResult) (bool, string, error) {
	return false, "MATCH: no - empty room", nil
}

func TestStartAndStopVisualWatchTools(t *testing.T) {
	camSvc := camera.NewService(camera.Config{
		Enabled:         true,
		DefaultProvider: "stub",
		RequireConsent:  true,
	}, map[string]camera.Provider{"stub": watchTestProvider{}})
	mgr := camera.NewVisualWatchManager(camSvc, watchTestEval{})

	startTool := NewStartVisualWatchTool(mgr, nil)
	stopTool := NewStopVisualWatchTool(mgr)

	// Without ConsentConfirmed, start_visual_watch must fail closed.
	if _, err := startTool.Execute(context.Background(), `{"condition":"cat returns"}`, &Context{}); err == nil {
		t.Fatal("expected consent error without ConsentConfirmed")
	}

	// With ConsentConfirmed, start succeeds and stop cancels cleanly.
	res, err := startTool.Execute(context.Background(), `{"condition":"cat returns","interval_seconds":60,"duration_minutes":1}`, &Context{
		SessionID:        "s1",
		ConsentConfirmed: true,
	})
	if err != nil {
		t.Fatalf("start_visual_watch: %v", err)
	}
	if !strings.Contains(res.Output, "watch-1") {
		t.Fatalf("expected watch-1 in output, got %q", res.Output)
	}

	stopRes, err := stopTool.Execute(context.Background(), `{"watch_id":"watch-1"}`, &Context{})
	if err != nil {
		t.Fatalf("stop_visual_watch: %v", err)
	}
	if !strings.Contains(stopRes.Output, "Stopped visual watch watch-1") {
		t.Fatalf("unexpected stop output: %q", stopRes.Output)
	}
}
