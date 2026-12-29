package slowpath

import (
	"context"
	"strings"
	"testing"
	"time"
)

type captureNotifier struct {
	delivered []Inform
}

func (c *captureNotifier) Deliver(_ context.Context, inform Inform) {
	c.delivered = append(c.delivered, inform)
}

func TestInformer_NarratesRealLivenessSignals(t *testing.T) {
	cases := []struct {
		name     string
		sig      LivenessSignal
		nearDL   bool
		contains string
	}{
		{
			name:     "queued with ahead count",
			sig:      LivenessSignal{State: LivenessQueued, QueueAhead: 2, Provider: "local-chat"},
			contains: "2 ahead",
		},
		{
			name:     "live generating response",
			sig:      LivenessSignal{State: LivenessLive, Activity: "generating response"},
			contains: "generating response",
		},
		{
			name:     "stalled reports stall honestly",
			sig:      LivenessSignal{State: LivenessStalled, Activity: "waiting before model call"},
			contains: "appears stalled",
		},
		{
			name:     "near deadline appends continue/stop offer",
			sig:      LivenessSignal{State: LivenessLive, Activity: "generating response"},
			nearDL:   true,
			contains: "Want me to keep going",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			capVal := &captureNotifier{}
			inf := NewInformer(capVal)
			ctx := context.Background()
			if tc.nearDL {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 5*time.Second)
				defer cancel()
			}
			sig := tc.sig
			inf.Notify(ctx, "sess-"+tc.name, Inform{
				Platform: "telegram",
				ChatID:   "chat-1",
				Signal:   &sig,
			})
			if len(capVal.delivered) != 1 {
				t.Fatalf("expected 1 notice, got %d", len(capVal.delivered))
			}
			msg := capVal.delivered[0].Message
			if !strings.Contains(msg, tc.contains) {
				t.Fatalf("message %q does not contain %q", msg, tc.contains)
			}
		})
	}
}
