package channel

import (
	"context"
	"fmt"
	"strings"

	"roboticus/internal/core"
)

// onboardingCommand is the in-chat verb that binds a new sender to an RBAC role.
// Onboarding is operator-INITIATED by design (identity roadmap #19): an existing
// operator confers a role on someone; a sender can never self-claim one.
const onboardingCommand = "/grant"

// rbacGranter is the subset of *db.RBACRepository the onboarding path uses. Taking
// an interface (not the concrete repo) keeps the authority gate unit-testable and
// keeps this file from importing internal/db just to name a type.
type rbacGranter interface {
	CreateUser(ctx context.Context, name, actor string) (string, error)
	BindSender(ctx context.Context, userID, channel, senderID, actor string) (string, error)
	SetRole(ctx context.Context, userID, role, actor string) error
}

// onboardingRequest is the resolved context for one potential onboarding command:
// the raw message text, the channel it arrived on, and the INVOKER's already-
// resolved authority and sender id. InvokerAuthority comes from the existing
// LookupPrincipal resolution path (an unbound/unknown sender floors at
// AuthorityExternal); this code never resolves authority itself, so there is no
// alternate trust path and no self-claim path.
type onboardingRequest struct {
	Text             string
	Channel          string
	InvokerAuthority core.AuthorityLevel
	InvokerSenderID  string
}

// onboardingResult reports what the onboarding handler did with a message.
//
//	Handled  = the text was a /grant command this handler owns (so the caller
//	           should not pass it on to the normal pipeline).
//	Refused  = the command was recognized but denied (non-operator, bad role,
//	           or malformed). A refusal is always explicit, never silent.
//	Reply    = operator-facing text to send back (the refusal reason or the
//	           grant confirmation).
type onboardingResult struct {
	Handled bool
	Refused bool
	Reply   string
}

// validOnboardingRole reports whether role is a member of the RBAC role set. The
// role string is stored verbatim and later mapped by core.RoleToAuthority, which
// floors unknown values at External — so accepting an unrecognized role would
// silently store a dead string. We reject it up front instead.
func validOnboardingRole(role string) bool {
	switch role {
	case core.RoleOperator, core.RolePeer, core.RoleExternal:
		return true
	default:
		return false
	}
}

// handleOnboardingCommand is the authority-gated onboarding entry point. It only
// acts on the /grant command; any other text returns Handled=false so the caller
// routes it normally.
//
// HARD authority gate: a /grant is honored ONLY when the invoker's resolved
// authority is exactly AuthorityOperator. Every lower level (External, Peer,
// SelfGenerated) is refused with an explicit reply and writes nothing — this is
// the anti-self-claim invariant. Because InvokerAuthority is supplied by the
// existing RBAC resolution (unknown senders floor at External), an unknown sender
// can never promote itself, even when it names itself as the target.
func handleOnboardingCommand(ctx context.Context, granter rbacGranter, req onboardingRequest) (onboardingResult, error) {
	fields := strings.Fields(req.Text)
	if len(fields) == 0 || fields[0] != onboardingCommand {
		return onboardingResult{Handled: false}, nil
	}

	// From here the message is a /grant command we own: every exit is Handled.
	if req.InvokerAuthority != core.AuthorityOperator {
		return onboardingResult{
			Handled: true,
			Refused: true,
			Reply:   "Refused: only an operator can grant a role. Authority is operator-granted, never self-claimed.",
		}, nil
	}

	if len(fields) != 3 {
		return onboardingResult{
			Handled: true,
			Refused: true,
			Reply:   fmt.Sprintf("Usage: %s <role> <sender_id>  (role: %s, %s, %s)", onboardingCommand, core.RoleOperator, core.RolePeer, core.RoleExternal),
		}, nil
	}

	role := strings.ToLower(fields[1])
	targetSender := fields[2]
	if !validOnboardingRole(role) {
		return onboardingResult{
			Handled: true,
			Refused: true,
			Reply:   fmt.Sprintf("Refused: unknown role %q. Valid roles: %s, %s, %s.", fields[1], core.RoleOperator, core.RolePeer, core.RoleExternal),
		}, nil
	}

	actor := req.Channel + ":" + req.InvokerSenderID
	if err := grantRole(ctx, granter, req.Channel, targetSender, role, actor); err != nil {
		return onboardingResult{Handled: true}, fmt.Errorf("onboarding grant failed: %w", err)
	}

	return onboardingResult{
		Handled: true,
		Reply:   fmt.Sprintf("Granted role %s to %s:%s.", role, req.Channel, targetSender),
	}, nil
}

// HandleOnboarding is the exported daemon-facing entry point for the inbound
// dispatch. It returns handled=true when the text was the /grant command this
// path owns (so the caller must NOT route it to the normal pipeline), the
// operator-facing reply to send back, and any write error. The granter is the
// daemon's *db.RBACRepository (it satisfies the unexported rbacGranter), and
// invokerAuthority is the SAME effective authority the pipeline resolves — so the
// hard operator gate cannot be bypassed via this seam.
func HandleOnboarding(ctx context.Context, granter rbacGranter, text, channelName, invokerSenderID string, invokerAuthority core.AuthorityLevel) (handled bool, reply string, err error) {
	res, err := handleOnboardingCommand(ctx, granter, onboardingRequest{
		Text:             text,
		Channel:          channelName,
		InvokerSenderID:  invokerSenderID,
		InvokerAuthority: invokerAuthority,
	})
	return res.Handled, res.Reply, err
}

// grantRole creates the RBAC user, binds the target identity, and assigns the
// role. The binding takes effect through the existing LookupPrincipal resolution
// (this introduces no new resolution path). All three writes carry the operator's
// actor string for the audit trail (Rule 14).
func grantRole(ctx context.Context, granter rbacGranter, channel, senderID, role, actor string) error {
	userName := channel + ":" + senderID
	userID, err := granter.CreateUser(ctx, userName, actor)
	if err != nil {
		return fmt.Errorf("create user: %w", err)
	}
	if _, err := granter.BindSender(ctx, userID, channel, senderID, actor); err != nil {
		return fmt.Errorf("bind sender: %w", err)
	}
	if err := granter.SetRole(ctx, userID, role, actor); err != nil {
		return fmt.Errorf("set role: %w", err)
	}
	return nil
}
