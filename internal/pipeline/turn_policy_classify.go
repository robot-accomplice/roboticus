// Code organization: part of package pipeline, split from turn_policy.go (~500-line cap).
package pipeline

import "strings"

func looksLikeToolDemonstrationTurn(lower string) bool {
	if strings.TrimSpace(lower) == "" {
		return false
	}
	if !containsAnyMarker(lower, []string{"tool", "tools", "skill", "skills"}) {
		return false
	}
	return containsAnyMarker(lower, []string{
		"pick one", "choose one", "select one", "use one", "use it",
		"pick a", "choose a", "select a", "at random", "random",
	})
}

func looksLikePublicWebReadTurn(content string) bool {
	return IsFreshExternalInfoRequest(content)
}

// looksLikeSubagentDelegationTask detects a turn whose explicit intent is to
// hand work to a sub-agent (delegate/orchestrate). High precision: an explicit
// sub-agent reference is the primary signal; "delegate"/"orchestrate" paired
// with an agent/roster reference is the secondary signal. Generic "agent"
// mentions without a delegation verb do not qualify.
func looksLikeSubagentDelegationTask(lower string) bool {
	if strings.TrimSpace(lower) == "" {
		return false
	}
	// Substring (not word-boundary) matching so plurals/variants register:
	// "sub-agents", "subagents". An explicit sub-agent reference is decisive.
	if strings.Contains(lower, "subagent") ||
		strings.Contains(lower, "sub-agent") ||
		strings.Contains(lower, "sub agent") {
		return true
	}
	hasDelegationVerb := strings.Contains(lower, "delegate") ||
		strings.Contains(lower, "delegation") ||
		strings.Contains(lower, "orchestrate")
	hasAgentRef := strings.Contains(lower, "agent") ||
		strings.Contains(lower, "roster") ||
		strings.Contains(lower, "specialist")
	return hasDelegationVerb && hasAgentRef
}

// containsExplicitURL reports whether the turn carries a literal URL — the
// unambiguous web-read signal that the scheduling-vs-web tie-break must never
// override (mirrors the URL fast-path in IsFreshExternalInfoRequest).
func containsExplicitURL(lower string) bool {
	return strings.Contains(lower, "http://") ||
		strings.Contains(lower, "https://") ||
		strings.Contains(lower, "www.")
}

func looksLikeSchedulingTask(lower string) bool {
	if isContextSettingOnlyTurn(lower) {
		return false
	}
	if isSchedulerInventoryRequest(lower) {
		return true
	}
	directMarkers := []string{
		"schedule ", "reminder",
		"quiet ticker", "ticker", "runs every",
	}
	if containsAnyMarker(lower, directMarkers) {
		return true
	}
	if strings.Contains(lower, "cron job") {
		return true
	}
	return strings.Contains(lower, "cron") && containsAnyMarker(lower, []string{
		"create", "set up", "setup", "add", "delete", "remove", "list", "run ",
	})
}

func isContextSettingOnlyTurn(lower string) bool {
	lower = strings.ToLower(strings.TrimSpace(lower))
	if lower == "" {
		return false
	}
	hasContextDefinition := containsAnyMarker(lower, []string{
		"for the rest of this session",
		"from now on",
		"going forward",
		"when i say",
		"when i mention",
		"means ",
		"refer to",
		"call this",
		"call it",
	})
	if !hasContextDefinition {
		return false
	}
	return containsAnyMarker(lower, []string{
		"reply only",
		"respond only",
		"answer only",
		"reply with only",
		"respond with only",
		"acknowledge",
		"say noted",
	})
}

func directExecutionPolicyReason(requireArtifactWrite, requiresInspection, requiresAnalysisAuthoring bool) string {
	switch {
	case requiresAnalysisAuthoring:
		return "inspection-backed report authoring should stay on a focused analysis+authoring envelope"
	case requireArtifactWrite:
		return "direct artifact authoring should stay on a focused execution envelope"
	case requiresInspection:
		return "direct filesystem inspection should stay on a focused inspection envelope"
	default:
		return "simple direct task should stay on a focused execution envelope"
	}
}

func requiresExplicitAuthorityMutation(content string) bool {
	lower := strings.ToLower(content)
	persistenceMarkers := []string{
		"ingest", "record", "store", "save", "capture", "persist", "promote", "register",
	}
	authorityTargetMarkers := []string{
		"canonical memory",
		"semantic memory",
		"policy store",
		"instruction registry",
		"skill registry",
		"authority layer",
		"knowledge base",
	}
	return containsAnyMarker(lower, persistenceMarkers) && containsAnyMarker(lower, authorityTargetMarkers)
}

// communicationSendPhrases are explicit instructions to send a message out. They are
// matched as substrings so that "send it", "send the email" and "email zack" all
// register, and they are deliberately imperative forms: "send" alone is not enough,
// because "did you send it" and "i cannot send mail" are not instructions.
var communicationSendPhrases = []string{
	"send it", "send that", "send this", "send them",
	"send the email", "send an email", "send the mail", "send a mail",
	"send the message", "send a message", "send the reply", "send the draft",
	"email it", "email him", "email her", "email them",
	"reply to", "forward it", "forward that",
}

// communicationQuestionPrefixes mark a turn that ASKS about sending rather than
// ordering a send. A capability question ("can you send email?") must not take a send
// obligation: no answer to it can be discharged by a send, so the obligation would
// deadlock the turn the way the 2026-08-12 scheduling obligation did.
var communicationQuestionPrefixes = []string{
	"can you", "could you", "are you able", "do you have", "is it possible",
	"how do i", "how do you", "how can", "what ", "which ", "why ",
	"did you", "have you", "are there", "is there",
}

// communicationNegations suppress the signal. Fail toward NO obligation: a missed
// obligation leaves today's behavior, a false one stalls a turn that cannot discharge it.
var communicationNegations = []string{"do not send", "don't send", "never send", "do not email", "don't email"}

// looksLikeCommunicationCommand reports an explicit instruction to send a message to
// an outside recipient. Keyed on the COMMAND, not on the topic: a turn that merely
// mentions mail, or asks whether sending is possible, is not a send turn.
func looksLikeCommunicationCommand(lower string) bool {
	trimmed := strings.TrimSpace(lower)
	if trimmed == "" {
		return false
	}
	for _, negation := range communicationNegations {
		if strings.Contains(trimmed, negation) {
			return false
		}
	}
	for _, prefix := range communicationQuestionPrefixes {
		if strings.HasPrefix(trimmed, prefix) {
			return false
		}
	}
	// An imperative that OPENS with the verb: "email zack the report", "mail the
	// summary to the board". A later "email" is a noun far more often than a verb.
	if strings.HasPrefix(trimmed, "email ") || strings.HasPrefix(trimmed, "e-mail ") {
		return true
	}
	for _, phrase := range communicationSendPhrases {
		if strings.Contains(trimmed, phrase) {
			return true
		}
	}
	// A send verb plus a message noun: covers "send a test email to ...",
	// "post that update in slack", "message the team on slack".
	hasSendVerb := strings.Contains(trimmed, "send") ||
		strings.Contains(trimmed, "post ") ||
		strings.Contains(trimmed, "message ")
	hasMessageNoun := strings.Contains(trimmed, "email") ||
		strings.Contains(trimmed, "mail") ||
		strings.Contains(trimmed, "slack") ||
		strings.Contains(trimmed, "message")
	return hasSendVerb && hasMessageNoun
}
