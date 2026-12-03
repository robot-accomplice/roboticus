package retrypolicy

import "fmt"

// WebEvidenceAttributionPrefix is the single definition of how the web-read projector attributes an
// answer to its source, used BOTH to render it and to strip it back off.
//
// It was a literal in two files: rendered in the recovery projector and matched again in the
// projection-passthrough guard in package pipeline. That coupling is the reason the guard has to
// exist at all - a projection that laundered a passthrough behind its own prefix - so leaving the
// shape duplicated would let one side drift from the other silently.
const WebEvidenceAttributionPrefix = "From"

// FormatWebEvidenceAttribution renders a projected answer attributed to the source it came from.
func FormatWebEvidenceAttribution(url, summary string) string {
	return fmt.Sprintf("%s %s: %s", WebEvidenceAttributionPrefix, url, summary)
}
