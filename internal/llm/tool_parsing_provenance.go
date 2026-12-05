// Code organization: provenance gate for inline tool-call recovery, split from
// tool_parsing.go (~500-line cap).
package llm

import (
	"fmt"
	"regexp"
	"strings"
)

// The provenance gate distinguishes a model INVOKING a tool from a model DISPLAYING
// tool syntax. Recovery of an inline `<invoke>`/`<tool_call name=...>` from assistant
// text is a command-injection surface (the agent holds wallet, filesystem, web, and
// scheduling tools, and the recovery path is the steady state for weak local models),
// so a call the model is merely showing — an echoed example, a pasted doc, a fetched
// page — must never be recovered or executed. Two structural signals of "display":
//   1. the call sits inside a code fence or blockquote (redactQuotedRegions), and
//   2. the call is introduced by a quoting/attribution cue (redactAttributedCalls).
// A genuine invocation has neither.

// textRecoveredIDPrefix marks every tool call produced by the text-fallback parser
// (vs the provider's native structured channel). All recovery paths stamp it.
const textRecoveredIDPrefix = "text_"

// RecoveredFromText reports whether this call was recovered from assistant text by
// the fallback parser rather than emitted on the provider's native tool-call
// channel. Text-recovered calls are LOWER TRUST: they can originate in content the
// model echoed from an untrusted source, so dispatch applies tighter policy to them
// (e.g. exfil-composition denial) while leaving native-channel calls unchanged.
func (tc ToolCall) RecoveredFromText() bool {
	return strings.HasPrefix(tc.ID, textRecoveredIDPrefix)
}

// uniqueRecoveredIDs gives each recovered call its own id. The matchers mint ids from the tool
// name (text_<name>), so a response that repeats a call yields duplicates. A call and its result
// pair by id; with duplicates the history cannot pair, and the normalizer downgrades the whole
// span to a lossy transcript (arnold turn 913c3b0f: 161 calls, one id). A repeat gets _<n>; the
// first keeps its id, and the text_ provenance prefix is kept on all.
func uniqueRecoveredIDs(calls []ToolCall) []ToolCall {
	seen := make(map[string]int, len(calls))
	for i := range calls {
		id := calls[i].ID
		seen[id]++
		if n := seen[id]; n > 1 {
			calls[i].ID = fmt.Sprintf("%s_%d", id, n)
		}
	}
	return calls
}

var fencedCodeBlockPattern = regexp.MustCompile("(?s)```.*?```|~~~.*?~~~")
var blockquoteLinePattern = regexp.MustCompile(`(?m)^[ \t]*>.*$`)

func redactQuotedRegions(content string) string {
	content = fencedCodeBlockPattern.ReplaceAllString(content, "")
	content = blockquoteLinePattern.ReplaceAllString(content, "")
	return content
}

// attributionCueRE matches a quoting/attribution lead-in immediately before an
// inline tool-call block: the linguistic fingerprint of a model rendering tool
// syntax from a pasted doc, fetched page, or example. The `[^<]{0,40}$` tail anchors
// the cue within ~40 chars of the call start (no intervening `<`), so it only fires
// on a lead-in that actually introduces the following call. This extends the gate to
// the UN-fenced echo case (the re-ABORT security finding): absence of fencing alone
// is too weak a signal.
var attributionCueRE = regexp.MustCompile(`(?i)(for example|for instance|such as|e\.g\.|i\.e\.|like this|example:|quote:|you (?:pasted|wrote|sent|asked|said|typed)|the (?:page|doc|document|email|message|file|user|site|article|text|prompt) (?:says|said|reads?|contains?|shows?|wrote|has)|they wrote|it says)[^<]{0,40}$`)

// redactAttributedCalls blanks inline tool-call blocks introduced by an attribution
// cue, so an un-fenced echo of pasted/fetched `<invoke>` markup is not recovered or
// executed. A genuine invocation (the model emits the call as its own action, no
// quoting lead-in) is untouched.
func redactAttributedCalls(content string) string {
	for _, callRE := range []*regexp.Regexp{xmlInvokePattern, xmlToolCallPattern, qwenToolCallBlockPattern} {
		content = redactAttributedSpans(content, callRE)
	}
	return content
}

func redactAttributedSpans(content string, callRE *regexp.Regexp) string {
	locs := callRE.FindAllStringIndex(content, -1)
	if locs == nil {
		return content
	}
	var b strings.Builder
	prev := 0
	for _, loc := range locs {
		start, end := loc[0], loc[1]
		b.WriteString(content[prev:start])
		if !attributionCueRE.MatchString(content[:start]) {
			b.WriteString(content[start:end]) // genuine call: keep it
		}
		prev = end
	}
	b.WriteString(content[prev:])
	return b.String()
}
