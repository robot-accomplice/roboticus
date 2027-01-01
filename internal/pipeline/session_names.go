// Code organization: part of package pipeline, split by responsibility (~500-line cap).
package pipeline

import (
	"regexp"
	"strings"

	"roboticus/internal/llm"
	"roboticus/internal/pipeline/turntext"
)

// sessionName is a name the user gave something in this session, kept in the user's own words.
type sessionName struct {
	Name string
	// NamingTurn is the user turn that gave the name, verbatim.
	NamingTurn string
	// Referent is the user turn a "call that ..." names (the turn before the naming turn), verbatim;
	// empty when the naming turn carries its own definition ("'X' means Y").
	Referent string
}

var (
	// "call that narrowed concern continuity-under-interruption", "let's call it the-plan".
	callThatRe = regexp.MustCompile(`(?i)\bcall (?:that|this|it)\b[^.;:!?"'` + "`" + `]{0,60}?\s+["'` + "`" + `]?([A-Za-z][\w-]{2,60})["'` + "`" + `]?\s*(?:[.;:!?,]|$)`)
	// "'target docs dir' means /srv/docs".
	quotedMeansRe = regexp.MustCompile(`(?i)["'` + "`" + `]([^"'` + "`" + `]{2,40})["'` + "`" + `]\s+means\s+\S`)
	// "when I say staging, I mean the eu cluster".
	whenISayRe = regexp.MustCompile(`(?i)\bwhen i say\s+["'` + "`" + `]?([^,"'` + "`" + `]{2,40}?)["'` + "`" + `]?,?\s+i mean\s+\S`)
)

// extractSessionNames finds the names the user gave things, in order, from the session's user turns.
// Deterministic: the user's own words, never a model's paraphrase of them.
func extractSessionNames(messages []llm.Message) []sessionName {
	var names []sessionName
	seen := map[string]bool{}
	prevUser := ""
	add := func(n sessionName) {
		key := strings.ToLower(n.Name)
		if !seen[key] {
			seen[key] = true
			names = append(names, n)
		}
	}
	for _, m := range messages {
		if m.Role != "user" {
			continue
		}
		turn := strings.TrimSpace(m.Content)
		if mt := callThatRe.FindStringSubmatch(turn); mt != nil {
			add(sessionName{Name: mt[1], NamingTurn: turn, Referent: prevUser})
		}
		for _, re := range []*regexp.Regexp{quotedMeansRe, whenISayRe} {
			if mt := re.FindStringSubmatch(turn); mt != nil {
				add(sessionName{Name: strings.TrimSpace(mt[1]), NamingTurn: turn})
			}
		}
		prevUser = turn
	}
	return names
}

// sessionNamesNote renders the names as a trailing overlay for this turn, or "" when the turn does
// not refer back.
//
// WHY AFTER THE QUESTION, AND ONLY HERE. Twenty-four turns after the user named
// "continuity-under-interruption", the bundled 3B was asked what the discussion had been narrowed to.
// Replaying the exact request: 0 of 28 right with the full history present, verbatim or not, or with
// these names pinned BEFORE the question; 3 of 4 right with them pinned AFTER it (suite at 3d6a7307,
// long_mixed_topic_continuity). But context after the question also changes turns that need nothing
// from it: a reply-only literal ("answer with only READY") lost its contract when context followed the
// instruction. So the note is placed only on a turn that refers back or uses a name, and never on a
// literal-only turn.
func sessionNamesNote(names []sessionName, prompt string) string {
	if len(names) == 0 || replyOnlyLiteral(prompt) != "" {
		return ""
	}
	lower := strings.ToLower(prompt)
	refersBack := turntext.ReturnToPriorTopicPrompt(prompt)
	for _, n := range names {
		if strings.Contains(lower, strings.ToLower(n.Name)) {
			refersBack = true
		}
	}
	if !refersBack {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("[Named in this session] The user named these earlier; use them when the question refers back.")
	for _, n := range names {
		sb.WriteString("\n- \"" + n.Name + "\". The user, when naming it: \"" + n.NamingTurn + "\"")
		if n.Referent != "" {
			sb.WriteString(" It names the user's turn before: \"" + n.Referent + "\"")
		}
	}
	return sb.String()
}
