package main

import "testing"

// Schema validity is a scored criterion: a reply wrapped in a fence or prose must count as
// parsed (its facts are written) but not as strict, or the criterion cannot tell models apart.
func TestParseFactsSeparatesStrictFromRepaired(t *testing.T) {
	const obj = `{"facts":[{"subject":"we","predicate":"fly home on","object":"2026-12-12","valid_until":null,"sentence":"We fly home on 2026-12-12."}]}`
	cases := []struct {
		name           string
		in             string
		strict, parsed bool
		facts          int
	}{
		{"bare object", obj, true, true, 1},
		{"fenced", "```json\n" + obj + "\n```", false, true, 1},
		{"prose first", "Here are the facts: " + obj, false, true, 1},
		{"not json", "The principal flies home on Friday.", false, false, 0},
		{"empty list", `{"facts":[]}`, true, true, 0},
		{"fact without sentence is dropped", `{"facts":[{"subject":"a","predicate":"b","object":"c","sentence":" "}]}`, true, true, 0},
	}
	for _, c := range cases {
		facts, strict, parsed := parseFacts(c.in)
		if strict != c.strict || parsed != c.parsed || len(facts) != c.facts {
			t.Errorf("%s: strict=%v parsed=%v facts=%d, want %v %v %d", c.name, strict, parsed, len(facts), c.strict, c.parsed, c.facts)
		}
	}
}

// The no-model control (C1) must keep stated sentences and drop fragments such as "Thanks!",
// or it indexes noise and its recall is not a fair floor for the model candidates.
func TestSentenceFactsKeepsStatementsDropsFragments(t *testing.T) {
	got := sentenceFacts("Thanks! Our hotel is the Savoy Palace in Funchal.\nOk")
	if len(got) != 1 || got[0].Sentence != "Our hotel is the Savoy Palace in Funchal" {
		t.Fatalf("got %+v", got)
	}
}
