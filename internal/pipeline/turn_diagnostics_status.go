package pipeline

// Turn-diagnostic status tokens. These are the closed vocabulary used for the
// Status field on TurnDiagnosticEvent / TurnDiagnosticSummary and for the
// derivation that turns an event trail into a turn outcome. Comparing and
// assigning these as named constants keeps a typo from silently breaking status
// derivation (e.g. an event that should mark a turn degraded going unrecognized).
const (
	diagStatusRunning  = "running"
	diagStatusOK       = "ok"
	diagStatusDegraded = "degraded"
	diagStatusError    = "error"
	diagStatusWarning  = "warning"
)
