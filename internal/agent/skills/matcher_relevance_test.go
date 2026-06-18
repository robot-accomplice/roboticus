package skills

import "testing"

// ghola-like skill mirrors the installed ghola skill whose over-broad
// common-word triggers caused the Iran regression: "fetch up to date
// headlines on Iran" matched on the single common word "fetch" and the
// runtime emitted the ghola how-to instead of fetching.
func gholaLikeSkill() *Skill {
	return &Skill{
		Type: Instruction,
		Manifest: Manifest{
			Name:     "ghola",
			Triggers: Trigger{Keywords: []string{"ghola", "url", "REST", "http", "api", "download", "fetch", "request", "endpoint"}},
			Priority: 1,
		},
		Body: "Use ghola to make HTTP requests from the command line.",
	}
}

// TestMatcher_Relevance_IranRegression is the headline regression: an
// incidental single common-word trigger ("fetch") must NOT activate ghola.
func TestMatcher_Relevance_IranRegression(t *testing.T) {
	m := NewMatcher([]*Skill{gholaLikeSkill()})
	if got := m.Match("Why don't you fetch up to date headlines on the subject"); got != nil {
		t.Errorf("incidental common-word turn must not activate ghola, got %q", got.Name())
	}
}

// TestMatcher_Relevance_CommonWordAloneInsufficient asserts that any single
// common-word trigger on its own is insufficient to activate a skill.
func TestMatcher_Relevance_CommonWordAloneInsufficient(t *testing.T) {
	m := NewMatcher([]*Skill{gholaLikeSkill()})
	for _, input := range []string{
		"can you download the weekly report",
		"send a request to the team",
		"what's the api for this library",
		"get me a coffee",
	} {
		if got := m.Match(input); got != nil {
			t.Errorf("input %q must not activate ghola on a lone common word, got %q", input, got.Name())
		}
	}
}

// TestMatcher_Relevance_NamePresentActivates asserts the skill activates when
// its name appears as a whole word — an unambiguous request for that skill.
func TestMatcher_Relevance_NamePresentActivates(t *testing.T) {
	m := NewMatcher([]*Skill{gholaLikeSkill()})
	for _, input := range []string{
		"use ghola to fetch https://example.com",
		"use ghola to POST this JSON",
	} {
		if got := m.Match(input); got == nil {
			t.Errorf("input %q should activate ghola (name present)", input)
		}
	}
}

// TestMatcher_Relevance_MultipleTriggersActivate asserts that two or more
// distinct trigger hits clear the relevance bar even without the skill name.
func TestMatcher_Relevance_MultipleTriggersActivate(t *testing.T) {
	m := NewMatcher([]*Skill{gholaLikeSkill()})
	if got := m.Match("fetch this url for me"); got == nil {
		t.Error("two distinct triggers (fetch + url) should clear the relevance bar")
	}
}

// TestMatcher_Relevance_DistinctiveTriggerActivates asserts that a distinctive
// (non-common, e.g. the skill name) trigger present as a whole word activates.
func TestMatcher_Relevance_WholeWordNotSubstring(t *testing.T) {
	skill := &Skill{
		Type: Instruction,
		Manifest: Manifest{
			Name:     "ghola",
			Triggers: Trigger{Keywords: []string{"ghola"}},
			Priority: 1,
		},
		Body: "Use ghola.",
	}
	m := NewMatcher([]*Skill{skill})
	// "ghola" is the distinctive name and present as a whole word.
	if got := m.Match("run ghola now"); got == nil {
		t.Error("distinctive whole-word name trigger should activate")
	}
	// Substring-only occurrence inside a larger word must NOT activate
	// (this is the substring-vs-whole-word distinction the fix introduces).
	if got := m.Match("the ngholar protocol"); got != nil {
		t.Error("substring occurrence inside another word must not activate")
	}
}
