// Code organization: part of package browser, split from browser.go (~500-line cap).
package browser

import "strings"

// ExecutionMode is the operator-set posture that gates web ACTUATION at Browser.Execute — the single
// chokepoint every backend and every action funnels through. It is a CODE-ENFORCED safety boundary,
// not a model-trusted convention: in shadow mode the framework refuses to actuate, so a
// prompt-injection or a model slip cannot perform an irreversible real-world action (a form submit,
// a portal filing). This is the fix for the v1.6.0 ABORT premortem's convergent dealbreaker
// (shadow/plan-only was prompt-trusted, not enforced).
type ExecutionMode string

const (
	// ModeShadow is plan-only: read/observe actions run, but any actuation (click/type/set_file_input/
	// evaluate/clear_cookies) is REFUSED and staged, never executed. It is the DEFAULT and the
	// fail-closed resolution of any unknown/unset mode.
	ModeShadow ExecutionMode = "shadow"
	// ModeAssisted allows actuation; the irreversible action is gated for human approval via structural
	// element-role detection at actuation (assisted-mode gating = follow-up increment).
	ModeAssisted ExecutionMode = "assisted"
	// ModeAutonomous allows actuation without per-action approval (still subject to [approvals] config).
	ModeAutonomous ExecutionMode = "autonomous"
)

// NormalizeMode maps operator config to an ExecutionMode, FAIL-CLOSED: an empty, unknown, or
// misconfigured value resolves to ModeShadow (block actuation) — never to autonomous. This is what
// makes an unconfigured or typo'd instance safe by default instead of auto-actuating.
func NormalizeMode(raw string) ExecutionMode {
	switch ExecutionMode(strings.ToLower(strings.TrimSpace(raw))) {
	case ModeAssisted:
		return ModeAssisted
	case ModeAutonomous:
		return ModeAutonomous
	default:
		return ModeShadow
	}
}

// isActuationKind reports whether an action MUTATES page/form state or can perform an irreversible
// side effect — the set refused in shadow mode. Read/observe kinds (navigate/read_page/screenshot/
// get_cookies/history/pdf) are not actuation. Click/type are actuation even though implemented via
// JS eval, and evaluate is actuation-capable (arbitrary JS can submit or POST), so both are refused
// in shadow. clear_cookies mutates browser state and is refused too.
func isActuationKind(k ActionKind) bool {
	switch k {
	case ActionClick, ActionType, ActionSetFileInput, ActionEvaluate, ActionClearCookies:
		return true
	default:
		return false
	}
}
