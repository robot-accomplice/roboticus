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

// validOnboardingRole reports whether role is an accepted grant: a base RBAC role
// (operator/peer/external) or a packaged preset (assistant/read-only/restricted). This
// is FORMAT validation (the role is later mapped by core.RoleToAuthority — which floors
// unknown values at External — and, for a preset, carries a starting tool policy); it
// is NOT an authority decision.
func validOnboardingRole(role string) bool {
	switch role {
	case core.RoleOperator, core.RolePeer, core.RoleExternal:
		return true
	}
	_, ok := core.RolePresetByName(role)
	return ok
}

// onboardingRoleNames lists the accepted grant names (base roles + packaged presets)
// for usage/refusal text, so the operator-facing help never drifts from what the
// parser actually accepts.
func onboardingRoleNames() string {
	names := []string{core.RoleOperator, core.RolePeer, core.RoleExternal}
	for _, p := range core.RolePresets() {
		names = append(names, p.Name)
	}
	return strings.Join(names, ", ")
}

// ParseOnboarding recognizes and structures the /grant command. It accepts a base role
// or a packaged preset as the grant, and the target as an @username or a raw sender id.
// The two arguments may be given in EITHER order (/grant assistant @alice or
// /grant @alice assistant): the grant is whichever argument is a recognized role/preset,
// the other is the target. It performs NO authority check, NO @username resolution, and
// NO writes — those belong to the daemon layer.
//
//	isCommand=false                  -> not a /grant command; route it normally.
//	isCommand=true, intent != nil    -> a well-formed command for the daemon to authorize.
//	isCommand=true, intent == nil    -> the verb matched but the args are malformed or the
//	                                    role is invalid; usage carries the operator-facing
//	                                    reply (an explicit refusal, never silent).
func ParseOnboarding(text string) (intent *OnboardingIntent, isCommand bool, usage string) {
	fields := strings.Fields(text)
	if len(fields) == 0 || fields[0] != onboardingCommand {
		return nil, false, ""
	}
	if len(fields) != 3 {
		return nil, true, fmt.Sprintf("Usage: %s <role|preset> <@username|sender_id>  (role/preset: %s)",
			onboardingCommand, onboardingRoleNames())
	}
	// Order-independent: the grant is whichever argument is a recognized role/preset,
	// the other is the target. An @handle that collides with a role name is protected
	// by its leading '@' (validOnboardingRole never matches "@peer").
	a, b := strings.ToLower(fields[1]), strings.ToLower(fields[2])
	aRole, bRole := validOnboardingRole(a), validOnboardingRole(b)
	var role, target string
	switch {
	case aRole && !bRole:
		role, target = a, fields[2]
	case bRole && !aRole:
		role, target = b, fields[1]
	default:
		// Neither argument is a valid role/preset (unknown grant), or BOTH are
		// (ambiguous which is the target) — refuse explicitly rather than guess.
		return nil, true, fmt.Sprintf("Refused: name exactly one role/preset and one target. Valid role/preset: %s.",
			onboardingRoleNames())
	}
	return &OnboardingIntent{Role: role, TargetSender: target}, true, ""
}
