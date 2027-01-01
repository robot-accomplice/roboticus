package camera

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"roboticus/internal/llm"
)

type stubCamProvider struct{}

func (stubCamProvider) Name() string { return "stub" }
func (stubCamProvider) Capture(_ context.Context, _ CaptureRequest) (*Frame, error) {
	return &Frame{Data: []byte{0xff, 0xd8, 0xff}, ContentType: "image/jpeg", Provider: "stub"}, nil
}

type stubFrameEval struct {
	matched bool
	note    string
}

func (e stubFrameEval) EvaluateFrame(_ context.Context, _ string, _ *CaptureResult) (bool, string, error) {
	return e.matched, e.note, nil
}

func TestVisualWatchManager_EnforcesConsentAndTriggersOnMatch(t *testing.T) {
	svc := NewService(Config{
		Enabled:         true,
		DefaultProvider: "stub",
		RequireConsent:  true,
	}, map[string]Provider{"stub": stubCamProvider{}})

	mgr := NewVisualWatchManager(svc, stubFrameEval{matched: true, note: "MATCH: yes - person entered"})

	// Missing consent must be rejected.
	if _, err := mgr.Start(context.Background(), WatchSpec{
		Condition: "someone enters",
		Capture:   CaptureRequest{Consent: llm.ConsentUnknown},
	}); err == nil {
		t.Fatal("expected consent error when RequireConsent=true and consent is unknown")
	}

	// Granted consent runs and fires OnMatch once in OneShot mode.
	matchedCh := make(chan string, 1)
	var hits atomic.Int32
	info, err := mgr.Start(context.Background(), WatchSpec{
		Condition:   "someone enters",
		Interval:    20 * time.Millisecond,
		MaxDuration: 2 * time.Second,
		OneShot:     true,
		Capture:     CaptureRequest{Consent: llm.ConsentGranted},
		OnMatch: func(watchID, note string) {
			hits.Add(1)
			matchedCh <- note
		},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	select {
	case note := <-matchedCh:
		if note != "MATCH: yes - person entered" {
			t.Fatalf("unexpected note: %q", note)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("timed out waiting for visual watch match")
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 hit in one-shot mode, got %d", hits.Load())
	}
	_ = mgr.Stop(info.ID)
}
