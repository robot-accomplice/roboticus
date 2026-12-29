// Code organization: part of package tools. One file for the approval wording contract, because
// every gated tool that describes its own calls implements the interface declared here.
package tools

import (
	"strings"
	"unicode"
)

// ApprovalDescriber is the OPTIONAL interface a gated tool implements to describe one of its own
// calls to the person who must approve it.
//
// WHY THE WORDING LIVES ON THE TOOL. A generic renderer can only print the argument names the
// schema uses, so it produces "Platform: telegram / Recipient: 1000000001 / Text: ...". Those are
// the machine's words, not a sentence a person reads (Jon, 2026-11-23). The alternative, a central
// table of per-tool wording, would be a second place that has to stay in step with every schema.
// The tool already owns its argument names, so it owns the words for them. One mechanism, no
// table, each tool speaks for itself.
//
// args is the raw tool input, the same string the gate holds.
//
// reader is the QUALIFIED address of the person who reads the question, "<platform>:<id>", the
// same form security.operator_sender_ids takes. It is empty when that address is not known.
//
// IT IS QUALIFIED BECAUSE AN ID ALONE IS NOT AN ADDRESS. A tool uses it to write "you" in place of
// a chat id. An id compared without its platform says "you" for a send to the SAME NUMBER ON
// ANOTHER PLATFORM, which the model chooses. That would be the question telling a person a message
// goes to them when it does not.
//
// A DESCRIBER MUST ACCOUNT FOR EVERY ARGUMENT ITS Execute READS. A described call that leaves one
// out hides it from the only person who can refuse it. Return "" instead of describing a call the
// implementation cannot describe in full.
//
// It returns "" when it cannot describe this call, for example when args do not decode. The caller
// then falls back to the generic argument render, so a tool never has to handle a bad input here.
//
// LIMIT, NOT YET CLOSED. The values a tool quotes are model-authored. A model can write a message
// whose text imitates a second question, and nothing in this layer marks quoted text as literal.
// The fix is a literal segment in the channel formatters, which is where the platform rendering
// rules live; this interface cannot hold it. Every implementer therefore puts the fixed answer
// line LAST, after the quoted value, so the line a person acts on is the daemon's own.
type ApprovalDescriber interface {
	ApprovalQuestion(args, reader string) string
}

// approvalQuoteMaxChars bounds one quoted value in an approval question. A question is read on a
// phone and a tool argument can be a whole file. The reader needs enough to recognise the call.
const approvalQuoteMaxChars = 400

// quoteForApproval trims a value to one readable block. It keeps the line breaks a message or a
// mail body needs, unlike the one-line collapse the generic render uses for an unlabelled input.
func quoteForApproval(s string) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= approvalQuoteMaxChars {
		return s
	}
	return strings.TrimRightFunc(string(r[:approvalQuoteMaxChars]), unicode.IsSpace) + "..."
}

// platformLabel renders a channel name for a person: "telegram" becomes "Telegram". It upper-cases
// the first rune only, so a name that is already capitalised or an acronym is left alone.
func platformLabel(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	r := []rune(name)
	r[0] = unicode.ToUpper(r[0])
	return string(r)
}
