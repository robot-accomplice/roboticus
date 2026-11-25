package channel

import "testing"

// TestParseApprovalDecision_AnswersAndQualifiers pins the contract the daemon depends on: the
// answer word decides, and everything after it is handed back for the daemon to judge.
//
// It exists because the gate's safety rests on this split. If the parser ever consumed a sentence
// that merely STARTS with an answer word, an operator saying "go to the shop" would decide a
// pending privileged call. The parser is allowed to return Approve there only because the daemon
// drops a qualifier that names no waiting tool.
func TestParseApprovalDecision_AnswersAndQualifiers(t *testing.T) {
	tests := []struct {
		name      string
		in        string
		want      ApprovalDecision
		qualifier string
	}{
		{"bare yes", "yes", ApprovalDecisionApprove, ""},
		{"bare no", "no", ApprovalDecisionDeny, ""},
		{"case and punctuation", "  YES!  ", ApprovalDecisionApprove, ""},
		{"two word phrase", "go ahead", ApprovalDecisionApprove, ""},
		{"longest phrase wins", "no thanks", ApprovalDecisionDeny, ""},
		{"named tool", "yes slack_post_message", ApprovalDecisionApprove, "slack_post_message"},
		{"deny named tool", "no send_email", ApprovalDecisionDeny, "send_email"},
		{"phrase plus name", "go ahead send_email", ApprovalDecisionApprove, "send_email"},
		{"prose keeps the rest", "go to the shop", ApprovalDecisionApprove, "to the shop"},
		{"not an answer", "send the message please", ApprovalDecisionNone, ""},
		{"empty", "   ", ApprovalDecisionNone, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, qualifier := ParseApprovalDecision(tt.in)
			if got != tt.want {
				t.Errorf("decision = %v, want %v", got, tt.want)
			}
			if qualifier != tt.qualifier {
				t.Errorf("qualifier = %q, want %q", qualifier, tt.qualifier)
			}
		})
	}
}

// TestParseApprovalDecision_LongestPhraseFirst states WHY the match order matters on its own.
//
// "no thanks" is a denial. Matching one word first would read it as "no" with the qualifier
// "thanks", and the daemon would then find no waiting tool named "thanks" and let the message
// reach the model. The denial would be lost in silence and the request would time out.
func TestParseApprovalDecision_LongestPhraseFirst(t *testing.T) {
	got, qualifier := ParseApprovalDecision("no thanks")
	if got != ApprovalDecisionDeny || qualifier != "" {
		t.Fatalf("got (%v, %q), want (Deny, \"\")", got, qualifier)
	}
}
