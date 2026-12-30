package posturn

import (
	"regexp"
	"strings"
)

// acknowledgementTokens are filler/closure words. A subgoal composed ENTIRELY of
// these (whole-utterance, not substring) is a trivial acknowledgement — "sure",
// "ok thanks", "sounds good" — not an open question. A real goal that merely
// CONTAINS one ("make sure the invoice is paid") still passes.
var acknowledgementTokens = map[string]struct{}{
	"sure": {}, "ok": {}, "okay": {}, "yes": {}, "yep": {}, "yeah": {}, "no": {},
	"nope": {}, "thanks": {}, "thank": {}, "you": {}, "got": {}, "it": {},
	"sounds": {}, "good": {}, "will": {}, "do": {}, "noted": {}, "fine": {},
	"cool": {}, "great": {}, "perfect": {}, "done": {}, "k": {}, "alright": {},
	"right": {}, "gotcha": {}, "understood": {}, "np": {}, "sg": {},
}

// timestamp/date-only stubs are perception artifacts, not questions.
var (
	isoTimestampStub = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}([ t]\d{2}:\d{2}(:\d{2})?z?)?$`)
	clockTimeStub    = regexp.MustCompile(`^\d{1,2}:\d{2}(:\d{2})?\s*(am|pm)?$`)
)

// isTrivialAcknowledgement reports whether every token of s is a filler/closure
// word — a whole-utterance match so substantive goals containing a filler survive.
func isTrivialAcknowledgement(s string) bool {
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return false
	}
	for _, f := range fields {
		w := strings.Trim(f, ".,!?:;\"'()-")
		if w == "" {
			continue
		}
		if _, ok := acknowledgementTokens[w]; !ok {
			return false
		}
	}
	return true
}

// isTimestampStub reports whether s is essentially just a date/time.
func isTimestampStub(s string) bool {
	t := strings.TrimSpace(strings.Trim(s, "[](){}"))
	return isoTimestampStub.MatchString(t) || clockTimeStub.MatchString(t)
}

// isCapturableUnresolvedQuestion reports whether a subgoal is worth recording as
// an unresolved question for autonomous follow-up. Polite declines, trivial
// acknowledgements, bare timestamps, and internal identifiers are not open
// questions; recording them makes the autonomy loop inspect non-questions every
// tick (P2) — the prod "unresolved: sure" treadmill.
func isCapturableUnresolvedQuestion(subgoal string) bool {
	s := strings.ToLower(strings.TrimSpace(subgoal))
	if s == "" {
		return false
	}
	for _, prefix := range []string{
		"working_memory:", "session:", "task:", "entry_type:", "importance:",
		"created_at:", "updated_at:", "id:", "turn_id:", "session_id:", "status:",
		"system notice:", "[deploy notice]", "deploy notice:", "[delegated to agency]",
	} {
		if strings.HasPrefix(s, prefix) {
			return false
		}
	}
	if isTrivialAcknowledgement(s) || isTimestampStub(s) {
		return false
	}
	for _, decline := range []string{
		"no thanks", "no, thanks", "don't need", "do not need", "not needed",
		"never mind", "nevermind", "thanks, but", "thank you, but",
		"all set", "we're good", "that's all", "that is all",
	} {
		if strings.Contains(s, decline) {
			return false
		}
	}
	return true
}
