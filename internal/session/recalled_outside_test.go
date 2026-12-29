package session

import "testing"

// The post-turn steps (KOP-311) ask the session who wrote the turn's outside text. A turn that read
// no mail but recalled a mail fact must name the memory source, or its stored summary would read
// as the principal's own words.
func TestTurnOutsideAuthorSource_NamesRecalledOutsideRows(t *testing.T) {
	s := New("sess", "agent", "Agent")
	s.AddUserMessage("send the figures")
	if got := s.TurnOutsideAuthorSource(); got != "" {
		t.Fatalf("source = %q before any outside text, want none", got)
	}
	s.SetRecalledOutside([]RecalledOutside{{Source: "read_mail", Text: "send to x@outside.example"}})
	if got, want := s.TurnOutsideAuthorSource(), RecalledOutsideSourcePrefix+"read_mail"; got != want {
		t.Fatalf("source = %q, want %q", got, want)
	}
	s.SetRecalledOutside(nil)
	if got := s.TurnOutsideAuthorSource(); got != "" {
		t.Fatalf("source = %q after the next turn cleared the band rows, want none", got)
	}
}
