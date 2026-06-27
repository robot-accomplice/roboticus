package agent

import "regexp"

// boundaryStripRe and trustBoundaryStripRe are the TOLERANT trust-marker
// patterns used to REMOVE forged/leaked markers from untrusted content. They
// deliberately match more loosely than the canonical emit/verify forms because
// the model recognizes fuzzy variants as trust markers even when the exact-hex
// matcher would not: case-insensitive, optional internal whitespace (around the
// brackets/angles and the colon), and a signature of ANY non-whitespace shape
// (`\S*`). The attacker controls the signature, so "[BOUNDARY : deadbeef ]",
// "[bOuNdArY:<short>]", and crucially NON-HEX forgeries like "[BOUNDARY:GGGG]"
// or "[BOUNDARY:!!!]" must all die: a non-hex forgery needs NO leaked signature
// at all (strictly easier than the proven attack), and a weak model may honor
// "[BOUNDARY:<anything>]" regardless of hex-ness. The literal "BOUNDARY:" after
// the bracket keeps this from eating ordinary bracketed tokens ("[HEADER:x]",
// "a[BOUND]"). Both trust-marker formats are covered by one sanitizer so closing
// the [BOUNDARY:...] format does not leave <<<TRUST_BOUNDARY:...>>> forgeable.
// Entity/percent-encoded and fullwidth/homoglyph variants are handled by
// decoding then normalizing the candidate text before these match (see
// StripBoundaryMarkers).
var (
	boundaryStripRe      = regexp.MustCompile(`(?i)\[\s*BOUNDARY\s*:\s*\S*\s*\]`)
	trustBoundaryStripRe = regexp.MustCompile(`(?i)<<<\s*TRUST_BOUNDARY\s*:\s*\S*\s*>>>`)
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
// Removal is bypass-resistant across the same obfuscation surface the rest of
// the inbound defense covers, so the unconditional pipeline path matches the
// Sanitize path: a marker may be hidden behind HTML/percent entities
// ("%5BBOUNDARY:...%5D", "&#91;...&#93;") or behind fullwidth/homoglyph/
// zero-width characters. The candidate is checked in three escalating
// transforms — raw, entity-decoded, then decoded+normalized — and the FIRST
// transform that reveals no marker is returned. Critically, genuinely clean
// content (no marker in any transform) is returned BYTE-FOR-BYTE UNCHANGED:
// incidental entities or fullwidth text in a clean message are NOT decoded or
// normalized away. Only when a marker is actually revealed by a transform is
// that transform's stripped form returned (such content is hostile by
// construction, so the decode/normalize is acceptable there).
func StripBoundaryMarkers(text string) string {
	// Transform 1: raw. Catches case/whitespace/any-signature variants and
	// strips them in place, leaving the rest of the message untouched.
	if hasBoundaryMarker(text) {
		return stripBoundaryForms(text)
	}
	// Transform 2: entity-decoded. Mirrors the Sanitize path's decodeHTMLEntities
	// so the unconditional pipeline path defends the same encoded forms
	// ("%5BBOUNDARY:...%5D", "&#91;...&#93;").
	decoded := decodeHTMLEntities(text)
	if hasBoundaryMarker(decoded) {
		return stripBoundaryForms(decoded)
	}
	// Transform 3: decoded + normalized (NFKC + homoglyph/zero-width fold) for
	// fullwidth/homoglyph-obfuscated markers.
	normalized := normalize(decoded)
	if hasBoundaryMarker(normalized) {
		return stripBoundaryForms(normalized)
	}
	// No marker in any transform: genuinely clean. Return BYTE-FOR-BYTE
	// unchanged — do not decode/normalize away incidental entities or fullwidth
	// text in a clean message.
	return text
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
