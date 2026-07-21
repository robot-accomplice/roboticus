// Code organization: part of package browser, split from browser.go (~500-line cap).
package browser

import (
	"fmt"
	"strings"
)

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
	// ModeAssisted is NOT IMPLEMENTED and resolves to ModeShadow. It was declared to mean "actuation
	// allowed, but each irreversible action gated for human approval" -- and that gate was never built:
	// Execute tests only for ModeShadow, so `assisted` actuated exactly like `autonomous` while its own
	// documentation promised a human in the loop. A named safety control that does not exist is worse
	// than no control, because it buys confidence nobody earned: an operator who knew it was absent
	// would have stayed in shadow. Until the gate exists this resolves fail-closed, and the operator is
	// told loudly (see AssistedModeUnavailableWarning) so the choice between shadow and autonomous is
	// made deliberately rather than inherited from a comment.
	ModeAssisted ExecutionMode = "assisted"
	// ModeAutonomous allows actuation without per-action approval (still subject to [approvals] config).
	ModeAutonomous ExecutionMode = "autonomous"
)

// AssistedModeUnavailableWarning is the startup diagnostic for an instance configured
// `mode = "assisted"`. Returns "" for every other value. Surfaced loudly at browser start rather
// than from NormalizeMode, which runs per action and would drown the log.
func AssistedModeUnavailableWarning(raw string) string {
	if ExecutionMode(strings.ToLower(strings.TrimSpace(raw))) != ModeAssisted {
		return ""
	}
	return `browser mode "assisted" is NOT IMPLEMENTED and has been resolved to "shadow" (actuation refused). ` +
		`Assisted was documented as gating each irreversible action for human approval; that gate does not exist, ` +
		`so the mode actuated identically to "autonomous". Set browser.mode explicitly: "shadow" to plan only, ` +
		`or "autonomous" to allow the agent to actuate without per-action approval.`
}

// NormalizeMode maps operator config to an ExecutionMode, FAIL-CLOSED: an empty, unknown, or
// misconfigured value resolves to ModeShadow (block actuation) — never to autonomous. This is what
// makes an unconfigured or typo'd instance safe by default instead of auto-actuating.
func NormalizeMode(raw string) ExecutionMode {
	switch ExecutionMode(strings.ToLower(strings.TrimSpace(raw))) {
	case ModeAutonomous:
		return ModeAutonomous
	default:
		// "assisted" lands here deliberately: its approval gate is unbuilt, so it must NOT actuate.
		// It resolves to shadow like any unknown value; AssistedModeUnavailableWarning explains why.
		return ModeShadow
	}
}

// UnrecognizedModeWarning is the startup diagnostic (MODE-1) for a browser.mode that is neither a
// recognized mode nor empty — a typo like "autonomus" that silently resolves to plan-only shadow,
// so the operator believes the agent is actuating while it quietly does nothing. Empty (unset) and
// the three recognized values ("shadow"/"assisted"/"autonomous") return "" — "assisted" has its own
// dedicated warning. Returns the warning string, or "" when no warning is warranted.
func UnrecognizedModeWarning(raw string) string {
	v := ExecutionMode(strings.ToLower(strings.TrimSpace(raw)))
	switch v {
	case "", ModeShadow, ModeAssisted, ModeAutonomous:
		return ""
	default:
		return fmt.Sprintf("browser.mode=%q is not a recognized mode and was treated as \"shadow\" (plan-only): the agent will NOT actuate. "+
			"Set browser.mode to \"shadow\", \"autonomous\", or leave it empty.", raw)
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

// IsActuationKind reports whether an action mutates page/browser state or can take an
// irreversible real-world side effect. Exported so surfaces OUTSIDE the agent loop -- the
// HTTP action endpoint in particular -- can apply the same classification rather than
// inventing a second, drifting list of "dangerous" kinds.
func IsActuationKind(k ActionKind) bool { return isActuationKind(k) }

// IsStateChangingKind reports whether an action changes browser or page state: every actuation kind
// PLUS navigation and tab management (navigate/switch_tab/close_tab). It is the HTTP boundary set
// (HTTP-1): a caller admitted only by the unauthenticated-loopback fallback proves nothing about its
// identity, so it must not drive the operator's logged-in Chrome to arbitrary URLs or close its tabs
// -- only PURE observation of the current state (read_page/screenshot/get_source/get_cookies/pdf/
// list_tabs/history) stays open for local diagnostics. Broader than IsActuationKind, which the agent
// loop's own approval + authority layer backstops; this endpoint has neither.
func IsStateChangingKind(k ActionKind) bool {
	if isActuationKind(k) {
		return true
	}
	switch k {
	// navigate + tab management + history navigation. reload re-issues the current page's request
	// (re-firing a POST or a side-effecting GET on the operator's authenticated tab); go_back/
	// go_forward move that real browser. For a keyless loopback caller these are not "pure
	// observation" -- they change what the operator's logged-in browser is doing -- so they are
	// gated over unauthenticated HTTP alongside navigate.
	case ActionNavigate, ActionSwitchTab, ActionCloseTab, ActionReload, ActionGoBack, ActionGoForward:
		return true
	default:
		return false
	}
}
