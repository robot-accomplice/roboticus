package agent

import "regexp"

// boundaryStripRe and trustBoundaryStripRe are the TOLERANT trust-marker
// patterns used to REMOVE forged/leaked markers from untrusted content. They
// deliberately match more loosely than the canonical emit/verify forms because
// the model recognizes fuzzy variants as trust markers even when the exact-hex
// matcher would not: case-insensitive, optional internal whitespace (around the
// brackets/angles and the colon), and hex of ANY length (the attacker controls
// the signature, so "[BOUNDARY : deadbeef ]" or "[bOuNdArY:<short>]" must die
// too). Both trust-marker formats are covered by one sanitizer so closing the
// [BOUNDARY:...] format does not leave <<<TRUST_BOUNDARY:...>>> forgeable.
// Fullwidth/homoglyph variants are handled by normalizing the candidate text
// (NFKC + homoglyph fold, see StripBoundaryMarkers) before these match.
var (
	boundaryStripRe      = regexp.MustCompile(`(?i)\[\s*BOUNDARY\s*:\s*[0-9a-f]*\s*\]`)
	trustBoundaryStripRe = regexp.MustCompile(`(?i)<<<\s*TRUST_BOUNDARY\s*:\s*[0-9a-f]*\s*>>>`)
)

// StripBoundaryMarkers removes every trust-boundary marker — both the
// [BOUNDARY:...] (signBoundary, system-prompt section delimiter) and the
// <<<TRUST_BOUNDARY:...>>> (TagContent) format — from untrusted text.
//
// A legitimate marker is produced ONLY by the framework during system-prompt
// assembly, with the secret key, and therefore belongs ONLY in the assembled
// system prompt. ANY marker appearing in untrusted inbound user content
// (forged) or echoed in model output (a leak) is illegitimate, so removal is
// unconditional and needs no key. This defeats the forged-boundary
// trust-elevation bypass at the framework boundary rather than relying on the
// model to obey an instruction to ignore the marker.
//
// Removal is bypass-resistant: a raw tolerant pass catches case/whitespace/
// any-hex-length variants without disturbing the rest of the message; only if a
// homoglyph/fullwidth-obfuscated marker is detected in the NORMALIZED copy
// (NFKC + homoglyph/zero-width fold) is the normalized, stripped form returned
// (acceptable, since such content is hostile by construction). Clean content
// with no marker is returned byte-for-byte unchanged.
func StripBoundaryMarkers(text string) string {
	stripped := stripBoundaryForms(text)
	if !hasBoundaryMarker(normalize(text)) {
		// No obfuscated marker hidden behind normalization; the raw pass is
		// sufficient and the rest of the message is left untouched.
		return stripped
	}
	// An obfuscated (fullwidth/homoglyph) marker is present; normalize the whole
	// candidate so the tolerant patterns see ASCII, then strip.
	return stripBoundaryForms(normalize(text))
}

// StripBoundaryMarkers is the InjectionDetector method form of the package
// function, letting the detector satisfy interfaces (pipeline.InjectionChecker)
// that bundle inbound boundary stripping with CheckInput/Sanitize.
func (d *InjectionDetector) StripBoundaryMarkers(text string) string {
	return StripBoundaryMarkers(text)
}

// stripBoundaryForms removes both tolerant trust-marker forms from s.
func stripBoundaryForms(s string) string {
	s = boundaryStripRe.ReplaceAllString(s, "")
	s = trustBoundaryStripRe.ReplaceAllString(s, "")
	return s
}

// hasBoundaryMarker reports whether s contains either tolerant trust-marker form.
func hasBoundaryMarker(s string) bool {
	return boundaryStripRe.MatchString(s) || trustBoundaryStripRe.MatchString(s)
}
