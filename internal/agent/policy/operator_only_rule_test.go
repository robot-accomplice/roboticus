package policy

import (
	"testing"

	"roboticus/internal/agent/tools"
	"roboticus/internal/core"
)

// Jon, 2026-11-17: "Only the operator may instruct the EA to do anything." The confused deputy:
// an allowlisted Slack peer asks the EA to read a conversation the peer is not in, or to post as
// the EA. Peer authority clears RiskCaution, so without this rule the read succeeds. These tests
// build the claim through the real channel resolution, so a change to how Slack senders resolve
// cannot silently re-open the path.
func slackClaim(t *testing.T, senderID string) *core.SecurityClaim {
	t.Helper()
	c := core.ResolveChannelClaim(&core.ChannelClaimContext{
		SenderID: senderID, ChatID: "C0CHAN", Channel: "slack",
		SenderInAllowlist: true, AllowlistConfigured: true,
		OperatorSenderIDs: []string{"U0OPERATOR"},
	}, core.DefaultClaimSecurityConfig())
	return &c
}

func operatorOnlyRegistry() *tools.Registry {
	reg := tools.NewRegistry()
	reg.Register(&mockToolAdapter{name: "slack_read_channel", risk: tools.RiskCaution})
	reg.Register(&mockToolAdapter{name: "slack_post_message", risk: tools.RiskDangerous})
	reg.Register(&mockToolAdapter{name: "echo", risk: tools.RiskSafe})
	return reg
}

func TestOperatorOnly_SlackPeerCannotStartAnyTool(t *testing.T) {
	peer := slackClaim(t, "U0PEER")
	if peer.Authority != core.AuthorityPeer {
		t.Fatalf("precondition: an allowlisted Slack sender resolves to Peer, got %s", peer.Authority)
	}
	pe := NewEngine(DefaultConfig())
	reg := operatorOnlyRegistry()
	// The read tool is the confused-deputy path; the write tool speaks for the EA; the safe tool
	// shows the rule is about WHO instructs, not about how risky the tool is.
	for _, name := range []string{"slack_read_channel", "slack_post_message", "echo"} {
		res := pe.EvaluateWithTools(&ToolCallRequest{
			ToolName: name, Arguments: `{}`, Authority: peer.Authority, SecurityClaim: peer,
		}, reg)
		if !res.Denied() || res.Rule != "operator_only" {
			t.Errorf("%s from an allowlisted non-operator Slack sender: got %+v, want a denial by operator_only", name, res)
		}
	}
}

func TestOperatorOnly_SlackOperatorIsNotBlocked(t *testing.T) {
	op := slackClaim(t, "U0OPERATOR")
	if op.Authority != core.AuthorityOperator {
		t.Fatalf("precondition: the operator identity resolves to Operator, got %s", op.Authority)
	}
	pe := NewEngine(DefaultConfig())
	reg := operatorOnlyRegistry()
	for _, name := range []string{"slack_read_channel", "echo"} {
		res := pe.EvaluateWithTools(&ToolCallRequest{
			ToolName: name, Arguments: `{}`, Authority: op.Authority, SecurityClaim: op,
		}, reg)
		if res.Denied() {
			t.Errorf("%s from the operator: got %+v, want allowed", name, res)
		}
	}
}

// Mail and the other messaging channels are under the same rule. The email case is the read_mail
// twin of the Slack confused deputy.
func TestOperatorOnly_PeerOnMailAndOtherChannelsCannotStartAnyTool(t *testing.T) {
	pe := NewEngine(DefaultConfig())
	reg := operatorOnlyRegistry()
	for _, ch := range []string{"email", "telegram", "discord", "signal", "whatsapp", "matrix"} {
		c := core.ResolveChannelClaim(&core.ChannelClaimContext{
			SenderID: "peer-1", ChatID: "chat-1", Channel: ch,
			SenderInAllowlist: true, AllowlistConfigured: true,
			OperatorSenderIDs: []string{"op-1"},
		}, core.DefaultClaimSecurityConfig())
		res := pe.EvaluateWithTools(&ToolCallRequest{
			ToolName: "echo", Arguments: `{}`, Authority: c.Authority, SecurityClaim: &c,
		}, reg)
		if !res.Denied() || res.Rule != "operator_only" {
			t.Errorf("%s allowlisted peer: got %+v, want a denial by operator_only", ch, res)
		}
	}
}

// A cron run is the system acting on a job the operator set up; the rule must not stop it.
func TestOperatorOnly_CronRunIsNotBlocked(t *testing.T) {
	c := core.SecurityClaim{Channel: "cron", Authority: core.AuthoritySelfGenerated, Ceiling: core.AuthorityOperator}
	res := NewEngine(DefaultConfig()).EvaluateWithTools(&ToolCallRequest{
		ToolName: "echo", Arguments: `{}`, Authority: c.Authority, SecurityClaim: &c,
	}, operatorOnlyRegistry())
	if res.Denied() {
		t.Fatalf("cron run: got %+v, want allowed", res)
	}
}
