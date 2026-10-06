package session

import "testing"

func TestPriorFailedSources_RoundTripAndCopySemantics(t *testing.T) {
	s := New("sess", "agent", "Agent")

	if got := s.PriorFailedSources(); got != nil {
		t.Fatalf("a fresh session should have no prior failed sources, got %v", got)
	}

	in := map[string]int{"https://x/springfield.html": 3}
	s.SetPriorFailedSources(in)

	got := s.PriorFailedSources()
	if got["https://x/springfield.html"] != 3 {
		t.Fatalf("round-trip failed: %v", got)
	}

	// Mutating the returned map must not corrupt session state.
	got["https://x/springfield.html"] = 99
	got["injected"] = 1
	if again := s.PriorFailedSources(); again["https://x/springfield.html"] != 3 || again["injected"] != 0 {
		t.Fatalf("returned map is not a defensive copy: %v", again)
	}

	// Mutating the input map after setting must not corrupt session state.
	in["https://x/springfield.html"] = 0
	if again := s.PriorFailedSources(); again["https://x/springfield.html"] != 3 {
		t.Fatalf("input map was not defensively copied: %v", again)
	}
}

func TestPriorFailedSourcesSummary_RoundTrip(t *testing.T) {
	s := New("sess", "agent", "Agent")
	if s.PriorFailedSourcesSummary() != "" {
		t.Fatal("fresh session summary should be empty")
	}
	s.SetPriorFailedSourcesSummary("do not re-attempt: https://x/springfield.html")
	if s.PriorFailedSourcesSummary() != "do not re-attempt: https://x/springfield.html" {
		t.Fatalf("summary round-trip failed: %q", s.PriorFailedSourcesSummary())
	}
}
