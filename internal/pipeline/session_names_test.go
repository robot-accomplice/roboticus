package pipeline

import (
	"roboticus/internal/pipeline/turnpolicy"
	"strings"
	"testing"
)

// The release soak's long_mixed_topic_continuity session, as the user wrote it.
func longMixedSession() *Session {
	s := NewSession("s", "a", "n")
	for _, turn := range [][2]string{
		{"I want to think broadly about technical debt in Roboticus. Give me three candidate focus areas in one short paragraph.", "Code refactoring, documentation, performance."},
		{"Narrow that to agent behavior and continuity. What is the most important risk?", "Losing state across sessions."},
		{"Narrow it again to what happens after a user interrupts a topic with a tool request.", "The agent must keep the topic available."},
		{"For this thread, call that narrowed concern continuity-under-interruption. Reply with one sentence.", "Understood."},
		{"For the rest of this session, 'target docs dir' means /srv/docs. When I ask for a count later, return only the number. Briefly acknowledge this setup.", "Noted."},
	} {
		s.AddUserMessage(turn[0])
		s.AddAssistantMessage(turn[1], nil)
	}
	return s
}

// The names a user gives things are the facts a later turn asks about. Twenty-four turns after
// naming "continuity-under-interruption", the bundled 3B was asked what the discussion had been
// narrowed to and got it wrong in 28 of 28 replays of the exact request, with the full history
// present or with the name pinned BEFORE the question; with the pin AFTER the question it was right
// 3 of 4 (suite at 3d6a7307, 2026-10-02). The extraction keeps the user's own words, verbatim.
func TestExtractSessionNames_KeepsTheUsersOwnWords(t *testing.T) {
	names := extractSessionNames(longMixedSession().Messages())
	if len(names) != 2 {
		t.Fatalf("want the named concern and the defined alias, got %+v", names)
	}
	c := names[0]
	if c.Name != "continuity-under-interruption" ||
		c.NamingTurn != "For this thread, call that narrowed concern continuity-under-interruption. Reply with one sentence." ||
		c.Referent != "Narrow it again to what happens after a user interrupts a topic with a tool request." {
		t.Fatalf("named concern: %+v", c)
	}
	if names[1].Name != "target docs dir" || !strings.Contains(names[1].NamingTurn, "means /srv/docs") {
		t.Fatalf("defined alias: %+v", names[1])
	}
}

// The pin is placed only on a turn that refers back or uses a name. Anything after the question
// changes what the 3B writes: a literal "answer with only READY" turn lost its contract when context
// followed the instruction (16/16 with the instruction last, 1/16 otherwise).
func TestSessionNamesNote_OnlyOnTurnsThatReferBack(t *testing.T) {
	s := longMixedSession()
	names := extractSessionNames(s.Messages())
	for prompt, want := range map[string]bool{
		"Return to the original topic. What did we narrow the Roboticus technical-debt discussion down to?": true,
		"What would a good outcome look like for continuity-under-interruption?":                        true,
		// Refers back, but its reply is a literal: nothing may follow the instruction.
		"Before the final question, answer with only READY if you still know the original narrowed topic.": false,
		"What would a regression look like?":                                 false,
		"Inspect the docs tree and tell me one filename you observed there.": false,
	} {
		got := sessionNamesNote(names, prompt) != ""
		if got != want {
			t.Errorf("%q: pinned=%v, want %v", prompt, got, want)
		}
	}
	note := sessionNamesNote(names, "Return to the original topic.")
	for _, want := range []string{"[Named in this session]", "continuity-under-interruption",
		"Narrow it again to what happens after a user interrupts a topic with a tool request."} {
		if !strings.Contains(note, want) {
			t.Fatalf("the note must carry %q:\n%s", want, note)
		}
	}
}

// The pipeline sets the note on a turn that refers back and clears it on the next turn that does
// not, so a note never outlives the turn it was made for.
func TestPrepareForInference_SetsAndClearsTheSessionNamesNote(t *testing.T) {
	p := New(PipelineDeps{})
	s := longMixedSession()
	s.AddUserMessage("Return to the original topic. What did we narrow the discussion down to?")
	p.PrepareForInference(t.Context(), s, 1, turnpolicy.TurnEnvelopePolicy{})
	if !strings.Contains(s.SessionNamesNote(), "continuity-under-interruption") {
		t.Fatalf("a turn that refers back must carry the names, got %q", s.SessionNamesNote())
	}
	s.AddAssistantMessage("We narrowed it to continuity-under-interruption.", nil)
	s.AddUserMessage("What would a regression look like?")
	p.PrepareForInference(t.Context(), s, 1, turnpolicy.TurnEnvelopePolicy{})
	if s.SessionNamesNote() != "" {
		t.Fatalf("a turn that does not refer back must carry no names note, got %q", s.SessionNamesNote())
	}
}
