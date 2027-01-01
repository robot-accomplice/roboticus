package routes

import (
	"context"
	"testing"

	"roboticus/internal/channel"
	"roboticus/internal/core"
)

// The webhook must build its security claim through the SAME builder as every other inbound path.
//
// It didn't. inboundToPipelineInput hand-rolled one:
//
//	Claim: &pipeline.ChannelClaimContext{
//	    SenderID: msg.SenderID, ChatID: msg.ChatID, Platform: msg.Platform,
//	    SenderInAllowlist:   true,   // <- ASSERTED, never checked
//	    AllowlistConfigured: true,
//	}
//
// Two defects on one path, both from the same omission:
//
//  1. ALLOWLIST BYPASS. core.ResolveChannelClaim grants sec.AllowlistAuthority on
//     `AllowlistConfigured && SenderInAllowlist`. Hardcoding both means EVERY sender arriving over the
//     webhook is granted allowlist authority without an allowlist check. The daemon's own path calls
//     core.Config.ChannelAllowlist(platform, senderID, chatID) for exactly this. The webhook is secret-gated
//     (ValidateWebhookSecret), so this is not open to the internet -- but every Telegram user who
//     messages the bot arrives here, and the allowlist is what decides which of them may talk to the
//     agent at all. A stranger gets Peer where the config says External.
//
//  2. RBAC TOOL POLICY INERT. PreResolvedPrincipal is never set, so ResolveSecurityClaim's RBAC branch
//     never runs and PrincipalResolution stays nil. config.go says what that costs: "Without this,
//     PrincipalResolution is nil on the live path and the rule always no-ops -- the policy would be a
//     finished-but-inert mechanism." Someone deliberately bound to a restrictive role has their tool
//     allow/deny list silently not enforced when they arrive over the webhook.
//
// And config.go:328 asserts the opposite of the code: "PreResolvedPrincipal is LIVE: the daemon wires
// rbacPreResolvedPrincipal for EVERY inbound message." False for this path. A comment claiming a
// guarantee the code does not make is the same defect as a tool reporting success beside a failure.
//
// The fix is a shared builder, not a second hand-rolled claim: two claim constructions drift, and the
// one nobody looks at is the one that rots. This test pins that the route CANNOT assert allowlist
// membership on its own.
func TestInboundToPipelineInput_DoesNotAssertAllowlistMembership(t *testing.T) {
	msg := channel.InboundMessage{
		Platform: "telegram",
		SenderID: "999999",
		ChatID:   "999999",
		Content:  "hello",
	}

	// A builder that reports the sender is NOT allowlisted and has no RBAC binding -- i.e. a stranger.
	in := inboundToPipelineInput(context.Background(), msg, func(_ context.Context, platform, senderID, chatID string) ClaimFacts {
		return ClaimFacts{SenderInAllowlist: false}
	})

	if in.Claim == nil {
		t.Fatal("no claim built")
	}
	if in.Claim.SenderInAllowlist {
		t.Error("the webhook asserted SenderInAllowlist=true for a sender the builder said is NOT " +
			"allowlisted: this is the allowlist bypass -- core.ResolveChannelClaim grants " +
			"AllowlistAuthority on exactly this flag")
	}
}

// The allowlisted case must still be granted: this is a correctness fix, not a lockout.
func TestInboundToPipelineInput_CarriesAllowlistMembershipWhenReal(t *testing.T) {
	msg := channel.InboundMessage{Platform: "telegram", SenderID: "42", ChatID: "42", Content: "hi"}
	in := inboundToPipelineInput(context.Background(), msg, func(_ context.Context, platform, senderID, chatID string) ClaimFacts {
		return ClaimFacts{
			SenderInAllowlist: true,
			TrustedSenderIDs:  []string{"42"},
			OperatorSenderIDs: []string{"42"},
		}
	})
	if !in.Claim.SenderInAllowlist {
		t.Error("a genuinely allowlisted sender lost their grant")
	}
	if len(in.Claim.TrustedSenderIDs) != 1 || len(in.Claim.OperatorSenderIDs) != 1 {
		t.Errorf("the webhook dropped the trusted/operator layers the daemon path carries: %+v", in.Claim)
	}
}

// The RBAC principal must reach the claim, or the per-role tool policy is inert on this path.
func TestInboundToPipelineInput_CarriesTheRBACPrincipal(t *testing.T) {
	msg := channel.InboundMessage{Platform: "telegram", SenderID: "7", ChatID: "7", Content: "hi"}
	in := inboundToPipelineInput(context.Background(), msg, func(_ context.Context, platform, senderID, chatID string) ClaimFacts {
		return ClaimFacts{SenderInAllowlist: true, PreResolvedPrincipal: &stubPrincipal}
	})
	if in.Claim.PreResolvedPrincipal == nil {
		t.Error("the RBAC principal never reached the claim: ResolveSecurityClaim's RBAC branch will " +
			"not run, PrincipalResolution stays nil, and the per-role tool policy no-ops -- a bound " +
			"restrictive role is silently unenforced on the webhook path")
	}
}

// Fail CLOSED with no builder: a route that cannot learn the facts must not invent them.
func TestInboundToPipelineInput_WithoutABuilderIsNotAllowlisted(t *testing.T) {
	msg := channel.InboundMessage{Platform: "telegram", SenderID: "1", ChatID: "1", Content: "hi"}
	in := inboundToPipelineInput(context.Background(), msg, nil)
	if in.Claim == nil {
		t.Fatal("no claim built")
	}
	if in.Claim.SenderInAllowlist {
		t.Error("with no claim builder the route asserted allowlist membership anyway: it cannot know, " +
			"so it must not claim -- the resolver treats this as anonymous/External, which is correct")
	}
}

// stubPrincipal stands in for an RBAC binding: the value is irrelevant, its ARRIVAL is the assertion.
var stubPrincipal = core.PrincipalResolution{}
