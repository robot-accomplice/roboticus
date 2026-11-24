package channel

import "strings"

// ApprovalDecision is the PARSED answer to a pending approval question.
//
// The connector's only job is to recognize the answer and structure it. The daemon layer owns
// the authority check and the decision write, exactly as it does for /grant and /admit.
type ApprovalDecision int

const (
	// ApprovalDecisionNone means the message is not an answer. It falls through to a normal turn.
	ApprovalDecisionNone ApprovalDecision = iota
	ApprovalDecisionApprove
	ApprovalDecisionDeny
)

// approveWords and denyWords are the WHOLE messages that count as an answer.
//
// The list is short and closed on purpose. A message that merely contains "yes" is a sentence
// the model should read, not a decision: "yes, but send it to the other channel" must reach the
// model. Only a message that says nothing except the answer decides a request.
var approveWords = map[string]bool{
	"y": true, "yes": true, "yep": true, "yeah": true,
	"ok": true, "okay": true, "approve": true, "approved": true,
	"go": true, "go ahead": true, "do it": true, "send it": true, "confirm": true,
}

var denyWords = map[string]bool{
	"n": true, "no": true, "nope": true,
	"deny": true, "denied": true, "cancel": true, "stop": true,
	"don't": true, "dont": true, "do not": true, "no thanks": true,
}

// ParseApprovalDecision reports whether the message is an answer to a pending approval question,
// which answer it is, and the text that follows the answer word.
//
// WHY a bare word is enough: the approval question is asked in the operator's own chat and the
// turn that asked it is suspended, so the question is the only one outstanding. Requiring a
// command verb would make the operator learn a syntax to answer a question they were just asked,
// which is the same failure as telling them to open a separate view (Jon, 2026-11-23).
//
// WHY THE REST IS RETURNED RATHER THAN REJECTED. More than one call can wait on the same person,
// and then the answer must say which one. The caller, not this parser, decides what the rest
// means: the daemon accepts it only when it names exactly one waiting tool, and treats anything
// else as an ordinary message for the model. That keeps "yes, but send it to the other channel"
// out of the decision path, which is the reason the whole-message rule existed.
func ParseApprovalDecision(text string) (ApprovalDecision, string) {
	s := strings.ToLower(strings.TrimSpace(text))
	s = strings.TrimRight(s, ".!")
	s = strings.Join(strings.Fields(s), " ") // collapse inner whitespace
	if s == "" {
		return ApprovalDecisionNone, ""
	}
	// Longest answer phrase first: "no thanks" must not match as "no" with the rest "thanks".
	for _, n := range []int{3, 2, 1} {
		head, rest := splitWords(s, n)
		if head == "" {
			continue
		}
		if approveWords[head] {
			return ApprovalDecisionApprove, rest
		}
		if denyWords[head] {
			return ApprovalDecisionDeny, rest
		}
	}
	return ApprovalDecisionNone, ""
}

// splitWords returns the first n words joined by one space, and the remainder. It returns "" when
// the text holds fewer than n words.
func splitWords(s string, n int) (string, string) {
	fields := strings.Fields(s)
	if len(fields) < n {
		return "", ""
	}
	return strings.Join(fields[:n], " "), strings.Join(fields[n:], " ")
}
