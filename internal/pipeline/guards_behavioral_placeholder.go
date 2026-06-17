// Code organization: part of package pipeline, split from guards_behavioral.go (~500-line cap).
package pipeline

import (
	"regexp"
	"strings"
)

// --- PlaceholderContentGuard ---

// PlaceholderContentGuard detects template/placeholder regurgitation where the
// model returns unfilled template text instead of a genuine response. This
// catches patterns like "[Insert topic here]", "[Your name]", etc.
type PlaceholderContentGuard struct{}

func (g *PlaceholderContentGuard) Name() string { return "placeholder_content" }

// CheckWithContext exempts turns where the operator EXPLICITLY asked for a
// template/skeleton/blank form: there the bracketed [Title]/[Date]/[Name]
// fields are the deliverable, not regurgitated boilerplate. Live over-fire
// (2026-06-10 brittle-phrase sweep probe): "give me a meeting-notes template"
// produced "# [Title]\nDate: [Date]\nAttendees: [Names]" and was retried to
// exhaustion. Turn-local prompt evidence gates the exemption; without a
// template request the guard is unchanged.
func (g *PlaceholderContentGuard) CheckWithContext(content string, ctx *GuardContext) GuardResult {
	if ctx != nil && promptRequestsTemplate(ctx.UserPrompt) {
		return GuardResult{Passed: true}
	}
	return g.Check(content)
}

// promptRequestsTemplate reports whether the user asked for a fill-in template,
// skeleton, blank form, or boilerplate the model is meant to leave with
// placeholder fields.
func promptRequestsTemplate(prompt string) bool {
	lower := strings.ToLower(prompt)
	return containsAnyMarker(lower, []string{
		"template", "skeleton", "boilerplate", "blank form", "fillable",
		"fill-in-the-blank", "fill in the blank", "placeholder", "scaffold",
		"starter document", "starter doc", "form to fill",
	})
}

func (g *PlaceholderContentGuard) Check(content string) GuardResult {
	lower := strings.ToLower(strings.TrimSpace(content))
	if lower == "[assistant message]" {
		return GuardResult{
			Passed:  false,
			Retry:   true,
			Reason:  "response contains literal assistant-message placeholder",
			Verdict: GuardRetryRequested,
		}
	}

	// Bracket-delimited placeholders (the exact failure mode observed).
	placeholderPatterns := []string{
		"[insert ", "[your ", "[add ", "[fill in",
		"[enter ", "[replace ", "[describe ",
		"[name", "[topic", "[subject",
		"[relevant ", "[specific ", "[appropriate ",
	}
	for _, p := range placeholderPatterns {
		if strings.Contains(lower, p) {
			return GuardResult{
				Passed:  false,
				Retry:   true,
				Reason:  "response contains unfilled template placeholder: " + p,
				Verdict: GuardRetryRequested,
			}
		}
	}

	// Common template boilerplate that signals the model regurgitated a template
	// instead of doing the actual work requested.
	templateSignals := []string{
		"lorem ipsum",
		"placeholder text",
		"example here",
		"insert the main topic",
		"insert topic",
		"insert a ",
		"here is a template",
	}
	for _, sig := range templateSignals {
		if strings.Contains(lower, sig) {
			return GuardResult{
				Passed:  false,
				Retry:   true,
				Reason:  "response appears to be template boilerplate: " + sig,
				Verdict: GuardRetryRequested,
			}
		}
	}

	// Asterisk/bold-delimited placeholders like **Insert X here**.
	if placeholderBoldRe.MatchString(content) {
		return GuardResult{
			Passed:  false,
			Retry:   true,
			Reason:  "response contains bold-formatted placeholder directive",
			Verdict: GuardRetryRequested,
		}
	}

	return GuardResult{Passed: true}
}

var placeholderBoldRe = regexp.MustCompile(`\*\*[Ii]nsert\b[^*]{3,60}\*\*`)
