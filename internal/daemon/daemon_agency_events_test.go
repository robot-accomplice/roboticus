package daemon

import (
	"testing"
	"time"

	"roboticus/internal/core"
)

func TestShouldTriggerPresenceArrival_RequiresRealTransition(t *testing.T) {
	now := time.Date(2026, 12, 31, 9, 0, 0, 0, time.UTC)
	if !shouldTriggerPresenceArrival("", time.Time{}, "Jon", now) {
		t.Fatal("first sighting must count as arrival")
	}
	if shouldTriggerPresenceArrival("Jon", now.Add(-5*time.Second), "Jon", now) {
		t.Fatal("continuous presence 5s later must not re-trigger arrival")
	}
	if !shouldTriggerPresenceArrival("Jon", now.Add(-31*time.Minute), "Jon", now) {
		t.Fatal("returning after >30m absence must trigger arrival")
	}
	if !shouldTriggerPresenceArrival("Jon", now.Add(-5*time.Second), "Ashley", now) {
		t.Fatal("different recognized person must trigger arrival")
	}
}

func TestTriggerAgencyOnEvent_CoalescesAndRespectsPause(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Agency.Enabled = true
	cfg.Agency.Paused = false

	d := &Daemon{
		cfg:             &cfg,
		agencyTriggerCh: make(chan struct{}, 1),
	}
	if !d.triggerAgencyOnEvent("presence_arrival", "Jon") {
		t.Fatal("expected first event trigger to queue")
	}
	if d.triggerAgencyOnEvent("a2a_peer", "Roboticus") {
		t.Fatal("second concurrent event trigger must coalesce non-blockingly")
	}

	<-d.agencyTriggerCh
	cfg.Agency.Paused = true
	if d.triggerAgencyOnEvent("presence_arrival", "Jon") {
		t.Fatal("paused agency must not accept event triggers")
	}
}
