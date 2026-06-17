package daemon

import (
	"strings"
	"testing"
)

// TestFundingNotificationLatch_NotifyOnceThenShutUp pins the anti-hounding
// contract: exactly one "paused" per outage episode (repeats suppressed), exactly
// one "restored" when it ends, and no lone "restored" without a preceding outage.
func TestFundingNotificationLatch_NotifyOnceThenShutUp(t *testing.T) {
	l := newFundingNotificationLatch()

	if !l.shouldNotify("moonshot", true) {
		t.Fatal("first outage must notify")
	}
	// Repeats while the episode is open — breaker reconfirmations, marginal
	// flapping, per-attempt skips — must all stay silent.
	for i := 0; i < 5; i++ {
		if l.shouldNotify("moonshot", true) {
			t.Fatalf("repeat outage #%d must be suppressed (no hounding)", i)
		}
	}
	if !l.shouldNotify("moonshot", false) {
		t.Fatal("recovery must notify once")
	}
	// A spurious/duplicate recovery with no open outage must not produce a lone
	// "restored".
	if l.shouldNotify("moonshot", false) {
		t.Fatal("recovery with no outstanding outage must be suppressed")
	}
	// A fresh outage after recovery is a new episode and notifies again.
	if !l.shouldNotify("moonshot", true) {
		t.Fatal("a new outage after recovery must notify again")
	}
}

// TestFundingNotificationLatch_PerProviderIndependent pins that providers latch
// independently — one being paused does not silence another.
func TestFundingNotificationLatch_PerProviderIndependent(t *testing.T) {
	l := newFundingNotificationLatch()
	if !l.shouldNotify("moonshot", true) {
		t.Fatal("moonshot first outage must notify")
	}
	if !l.shouldNotify("deepseek", true) {
		t.Fatal("deepseek outage must notify independently of moonshot")
	}
}

// TestFundingOperatorText pins the user-facing recovery journey copy: the paused
// message must name the provider and BOTH recovery paths (auto-retry and the
// immediate reset command) so the user knows how to get funding back; the
// restored message must confirm the provider is in rotation again. This is the
// visible half of funding-aware routing — deprioritizing a provider silently is
// not a recovery path.
func TestFundingOperatorText(t *testing.T) {
	paused := fundingOperatorText("moonshot", true)
	for _, want := range []string{"moonshot", "out of credits", "paused", "circuit reset moonshot", "automatically"} {
		if !strings.Contains(paused, want) {
			t.Errorf("paused copy missing %q: %s", want, paused)
		}
	}

	restored := fundingOperatorText("moonshot", false)
	for _, want := range []string{"moonshot", "restored", "rotation"} {
		if !strings.Contains(restored, want) {
			t.Errorf("restored copy missing %q: %s", want, restored)
		}
	}
}
