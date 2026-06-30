package channel

import (
	"fmt"
	"strings"

	"roboticus/internal/core"
)

// onboardingCommand is the in-chat verb that binds a new sender to an RBAC role.
// Onboarding is operator-INITIATED by design (identity roadmap #19): an existing
// operator confers a role on someone; a sender can never self-claim one.
const onboardingCommand = "/grant"

// OnboardingIntent is the PARSED /grant command. The connector's only job is to
// recognize and structure the command (connectors parse/call/format only) — the
// authority gate and the RBAC write live in the daemon/service layer, which owns
// authority decisions and durable-state writes.
type OnboardingIntent struct {
	Role         string
	TargetSender string
}

// validOnboardingRole reports whether role is a member of the RBAC role set. This
// is FORMAT validation (the role is later mapped by core.RoleToAuthority, which
// floors unknown values at External — so an unrecognized role would store a dead
// string); it is NOT an authority decision.
func validOnboardingRole(role string) bool {
	switch role {
	case core.RoleOperator, core.RolePeer, core.RoleExternal:
		return true
	default:
		return false
	}
}

// ParseOnboarding recognizes and structures the /grant <role> <sender_id> command.
// It performs NO authority check and NO writes — those belong to the daemon layer.
//
//	isCommand=false                  -> not a /grant command; route it normally.
//	isCommand=true, intent != nil    -> a well-formed command for the daemon to authorize.
//	isCommand=true, intent == nil    -> the verb matched but the args are malformed or
//	                                    the role is invalid; usage carries the operator-
//	                                    facing reply (an explicit refusal, never silent).
func ParseOnboarding(text string) (intent *OnboardingIntent, isCommand bool, usage string) {
	fields := strings.Fields(text)
	if len(fields) == 0 || fields[0] != onboardingCommand {
		return nil, false, ""
	}
	if len(fields) != 3 {
		return nil, true, fmt.Sprintf("Usage: %s <role> <sender_id>  (role: %s, %s, %s)",
			onboardingCommand, core.RoleOperator, core.RolePeer, core.RoleExternal)
	}
	role := strings.ToLower(fields[1])
	if !validOnboardingRole(role) {
		return nil, true, fmt.Sprintf("Refused: unknown role %q. Valid roles: %s, %s, %s.",
			fields[1], core.RoleOperator, core.RolePeer, core.RoleExternal)
	}
	return &OnboardingIntent{Role: role, TargetSender: fields[2]}, true, ""
}
