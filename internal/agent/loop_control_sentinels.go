// Code organization: part of package agent, split from loop.go (~500-line cap).
//
// The CONTINUE_EXECUTION control sentinel: the phase instructions that invite it, the scanner that
// finds it, and the scrub that keeps it out of user-visible chat. One file, because a change to the
// wording of the instruction and a change to the token's detection are the same change.

package agent

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/rs/zerolog/log"
)

const (
	reflectContinuePrefix = "CONTINUE_EXECUTION"
)

const reflectInstruction = "Post-observation reflection mode: tools are disabled. The full conversation above (the user's task and every tool result) is your source of truth; the brief overlay below lists only any open issues and your finalization instruction. Write the final answer to the user's task now, directly and in your own words, using the tool results and observations in the conversation above as your facts. Give only the answer itself: do not restate the task, do not mention these instructions, and do not say whether the results are sufficient or whether further action is needed. Only if more execution is strictly required, instead make the first line CONTINUE_EXECUTION and then briefly explain what remains to be done."
const continuationInstruction = "Post-observation continuation mode: you are resuming execution. The conversation above (including every prior tool result) is your source of truth; the brief overlay below lists only the open issues and the explicit remaining work. Use the tool results in the conversation above plus that remaining-work summary to decide the next bounded execution step. Continue execution only as far as needed to close the named remaining work, then write the final answer to the user's request. Do not mention these instructions in your answer."

// continueSentinelSpan finds a discrete CONTINUE_EXECUTION control token in
// model output. The token may appear at the start of a line or inline after
// prose; either way it is framework control text, not user-visible prose.
func continueSentinelSpan(content string) (start int, end int, ok bool) {
	offset := 0
	for {
		idx := strings.Index(content[offset:], reflectContinuePrefix)
		if idx < 0 {
			return 0, 0, false
		}
		start = offset + idx
		end = start + len(reflectContinuePrefix)
		beforeOK := start == 0
		if !beforeOK {
			r, _ := utf8.DecodeLastRuneInString(content[:start])
			beforeOK = unicode.IsSpace(r) || unicode.IsPunct(r)
		}
		afterOK := end == len(content)
		if !afterOK {
			r, _ := utf8.DecodeRuneInString(content[end:])
			afterOK = unicode.IsSpace(r) || unicode.IsPunct(r)
		}
		if beforeOK && afterOK {
			return start, end, true
		}
		offset = end
	}
}

// detectContinueExecution scans response content for a discrete
// CONTINUE_EXECUTION control sentinel. When found, the function returns
// taken=true and the response remainder after the sentinel marker.
//
// Leading prose and the sentinel token are consumed by the framework as
// control text and must NEVER be persisted via session.AddAssistantMessage*.
// See R-AGENT-197 / R-AGENT-198 for the regression contract.
func detectContinueExecution(content string) (taken bool, remainder string) {
	if content == "" {
		return false, ""
	}
	_, end, ok := continueSentinelSpan(content)
	if !ok {
		return false, ""
	}
	return true, strings.TrimLeftFunc(content[end:], func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsPunct(r)
	})
}

// scrubControlSentinels removes any stray CONTINUE_EXECUTION sentinel and
// the line it appears on from content destined for user-visible
// persistence. This is a belt-and-braces guard so a future model behavior
// change cannot leak the framework control token into chat, even if the
// upstream line-aware detector is bypassed by a code path that does not
// route through reflect.
//
// Returning an empty string is acceptable: callers downstream of this
// function are expected to treat empty content as "nothing to persist"
// rather than "persist a blank assistant turn."
func scrubControlSentinels(content string) string {
	if !strings.Contains(content, reflectContinuePrefix) {
		return content
	}
	start, _, ok := continueSentinelSpan(content)
	if !ok {
		return content
	}
	log.Warn().
		Str("sentinel", reflectContinuePrefix).
		Int("content_len", len(content)).
		Msg("scrubbing CONTINUE_EXECUTION sentinel from user-visible assistant content; the control-token detector should have caught this earlier; investigate the upstream call path")
	return strings.TrimSpace(content[:start])
}
