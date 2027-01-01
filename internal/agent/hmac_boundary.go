package agent

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
)

const (
	boundaryPrefix = "<<<TRUST_BOUNDARY:"
	boundarySuffix = ">>>"
)

// TagContent wraps content with HMAC-verified trust boundaries.
// The boundaries allow downstream processing to verify that the content
// was produced by a trusted source (the agent) and not injected.
//
// The OPENING line depends only on the key; the CLOSING line carries the HMAC of the content.
// A local llama.cpp server reuses its saved prompt up to the first changed byte. When the
// opening line was the content HMAC, any change in the block changed byte 45 of the prompt, and
// the server re-read all of it (recorded 2026-12-08: 11 of 29 full re-reads, a cron run and a
// chat turn sharing the slot). Security is unchanged: a block verifies only with the content
// HMAC, which needs the key.
func TagContent(content string, secret []byte) string {
	return boundaryPrefix + openingTag(secret) + boundarySuffix + "\n" +
		content + "\n" +
		boundaryPrefix + computeHMAC(content, secret) + boundarySuffix
}

// boundaryOpenLabel is the fixed text whose HMAC is the opening tag of every tagged block.
const boundaryOpenLabel = "roboticus-trust-boundary-open"

func openingTag(secret []byte) string { return computeHMAC(boundaryOpenLabel, secret) }

// VerifyHMACBoundary checks if content has valid HMAC trust boundaries.
// Returns the inner content and true if valid, or the original content and false if not.
func VerifyHMACBoundary(tagged string, secret []byte) (string, bool) {
	lines := strings.Split(tagged, "\n")
	if len(lines) < 3 {
		return tagged, false
	}

	// Extract tags from first and last lines.
	firstTag := extractTag(lines[0])
	lastTag := extractTag(lines[len(lines)-1])
	if firstTag == "" || lastTag == "" || !hmac.Equal([]byte(firstTag), []byte(openingTag(secret))) {
		return tagged, false
	}

	// Reconstruct inner content.
	inner := strings.Join(lines[1:len(lines)-1], "\n")

	// Verify HMAC.
	expected := computeHMAC(inner, secret)
	if !hmac.Equal([]byte(lastTag), []byte(expected)) {
		return tagged, false
	}

	return inner, true
}

// StripHMACBoundaries removes trust boundary lines from content.
// Used when verification fails (attacker-forged boundaries).
func StripHMACBoundaries(s string) string {
	lines := strings.Split(s, "\n")
	var result []string
	for _, line := range lines {
		if !strings.HasPrefix(strings.TrimSpace(line), boundaryPrefix) {
			result = append(result, line)
		}
	}
	return strings.Join(result, "\n")
}

// SanitizeModelOutput applies the Rust-parity output sanitization pipeline:
// 1. Verify HMAC boundaries (if present)
// 2. Strip forged boundaries
// 3. L4 injection scan
func SanitizeModelOutput(content string, secret []byte, injection *InjectionDetector) string {
	// Step 1: HMAC boundary verification.
	if strings.Contains(content, boundaryPrefix) {
		inner, valid := VerifyHMACBoundary(content, secret)
		if valid {
			content = inner
		} else {
			// Forged boundaries — strip them.
			content = StripHMACBoundaries(content)
		}
	}

	// Step 1b: Strip [BOUNDARY:<64hex>] markers leaked into model output. These
	// signed system-prompt delimiters (signBoundary, prompt.go) belong only in
	// the assembled system prompt; a weak model reciting one into its output
	// leaks a live nonce an attacker can forge back in (the forged-boundary
	// trust-elevation bypass). Remove unconditionally — analogous to
	// StripHMACBoundaries above but for the [BOUNDARY:...] format — leaving
	// surrounding domain content untouched (only the exact marker form matches).
	content = StripBoundaryMarkers(content)

	// Step 2: Provider control-token cleanup. Some providers leak stop markers
	// into content; those are transport artifacts, not model-authored prose.
	content = StripProviderControlTokens(content)

	// Step 3: L4 injection scan.
	if injection != nil {
		score := injection.ScanOutput(content)
		if score.IsBlocked() {
			return ""
		}
	}

	return content
}

// chatTemplateControlTokens is the canonical set of literal chat-template /
// provider stop/delimiter control tokens. These are model control tokens, never
// legitimate authored prose: a provider may leak one as a trailing transport
// artifact (handled by StripProviderControlTokens, trailing only), and an
// attacker may inject one mid-message to mimic the chat template's role
// structure (handled by StripControlTokens, all occurrences). Defined ONCE here
// and shared by both the output-side trailing strip and the input-side
// all-occurrences strip so the token set never drifts between the two paths.
var chatTemplateControlTokens = []string{
	"<|im_start|>",
	"<|im_end|>",
	"<|eom|>",
	"<|endoftext|>",
	"</s>",
}

// StripProviderControlTokens removes known provider stop markers when they
// appear as trailing transport artifacts. It intentionally does not remove
// arbitrary inline text, because inline control-looking content may be part of
// the user's domain data.
func StripProviderControlTokens(content string) string {
	content = stripProviderRoleTokens(content)
	trimmed := strings.TrimSpace(content)
	for {
		changed := false
		for _, token := range chatTemplateControlTokens {
			if strings.HasSuffix(trimmed, token) {
				trimmed = strings.TrimSpace(strings.TrimSuffix(trimmed, token))
				changed = true
			}
		}
		if !changed {
			return trimmed
		}
	}
}

var providerRoleTokenPattern = regexp.MustCompile(`(?m)<\|(?:assistant|user|system|tool)\|>\s*`)

func stripProviderRoleTokens(content string) string {
	return strings.TrimSpace(providerRoleTokenPattern.ReplaceAllString(content, ""))
}

func computeHMAC(data string, secret []byte) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(data))
	return hex.EncodeToString(mac.Sum(nil))
}

func extractTag(line string) string {
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, boundaryPrefix) || !strings.HasSuffix(line, boundarySuffix) {
		return ""
	}
	// Extract hex tag between prefix and suffix.
	tag := line[len(boundaryPrefix) : len(line)-len(boundarySuffix)]
	// Validate it's hex.
	if _, err := hex.DecodeString(tag); err != nil {
		return ""
	}
	return tag
}
