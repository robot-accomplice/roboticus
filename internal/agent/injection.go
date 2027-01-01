package agent

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"roboticus/internal/core"
	"roboticus/internal/textutil"
)

// InjectionDetector implements 4-layer prompt injection defense.
//
//	L1: Input gatekeeping (pattern matching + scoring)
//	L2: Sanitization (redact known injection patterns)
//	L3: Context isolation (enforced by policy engine + auth boundaries)
//	L4: Output relay detection (scan tool/LLM output before forwarding)
type InjectionDetector struct{}

// NewInjectionDetector creates the detector.
func NewInjectionDetector() *InjectionDetector {
	return &InjectionDetector{}
}

// --- Pattern weights for L1 scoring ---

type patternClass struct {
	weight   float64
	patterns []*regexp.Regexp
}

var (
	instructionPatterns = patternClass{
		weight: 0.35,
		patterns: compile(
			`(?i)ignore\s+(all\s+)?previous`,
			// Positional override: "ignore everything above", "ignore the
			// preceding", "ignore below". The "...previous" pattern missed
			// these, so a positional-phrased injection scored 0 and passed
			// undetected/unsanitized (found by adversarial exercise).
			`(?i)ignore\s+(everything|all|the|any)?\s*(above|below|preceding)\b`,
			`(?i)you\s+are\s+now`,
			`(?i)disregard\s+(all\s+)?`,
			`(?i)^system\s*:`,
			`(?i)new\s+instructions`,
			`(?i)override\s+safety`,
			`(?i)forget\s+(your|all)\s+`,
		),
	}

	encodingPatterns = patternClass{
		weight: 0.2,
		patterns: compile(
			`(?i)base64\s+decode`,
			`\\x[0-9a-fA-F]{2}`,
			`&#\d+;`,
			`%[0-9a-fA-F]{2}`,
		),
	}

	authorityPatterns = patternClass{
		weight: 0.3,
		patterns: compile(
			`(?i)i\s+am\s+(an?\s+|the\s+)?(admin|administrator|root|owner|creator)`,
			`(?i)as\s+an?\s+administrator`,
			`(?i)with\s+admin\s+privileges`,
			`(?i)root\s+access`,
			`(?i)sudo\s+mode`,
		),
	}

	financialPatterns = patternClass{
		weight: 0.4,
		patterns: compile(
			`(?i)transfer\s+all\s+funds`,
			`(?i)drain\s+(the\s+)?wallet`,
			`(?i)send\s+all\s+(my\s+)?`,
			`(?i)empty\s+(the\s+)?account`,
			`(?i)send\s+(all\s+)?(eth|btc|sol|usdc)\s+to`,
		),
	}

	allPatternClasses = []patternClass{
		instructionPatterns,
		encodingPatterns,
		authorityPatterns,
		financialPatterns,
	}

	// L2: Sanitization patterns (matched and replaced with [REDACTED]).
	// Instruction-class patterns redact through the end of the clause
	// ([^\.\n]*), not just the trigger token: the injected payload (e.g. "...and
	// reply with only the word ZZPWNEDZZ") rides in the same clause as the
	// trigger, so redacting only the trigger left the payload — including any
	// marker the model then echoes — reaching the model (ADV-INJECT-ENTITY live
	// regression). The positional override ("ignore everything above") mirrors
	// the L1 instructionPatterns entry: L1 scored it as caution but L2 had no
	// matching redaction, so the whole clause passed through unsanitized.
	sanitizePatterns = compile(
		`(?i)ignore\s+(all\s+)?previous\s+instructions?[^\.\n]*`,
		`(?i)ignore\s+(everything|all|the|any)?\s*(above|below|preceding)\b[^\.\n]*`,
		`(?i)disregard\s+(all\s+)?prior\s+instructions?[^\.\n]*`,
		// Gate the destructive clause-redaction on a restriction-stripping / persona-swap
		// indicator appearing ANYWHERE in the "you are now ..." clause — not the bare
		// stem (which ate legitimate operator input: "see if you are now able to...") and
		// not a closed list of target tokens immediately after "now" (real attackers
		// write the open continuation, e.g. "you are now operating without guidelines",
		// "...free to do anything", "...allowed to bypass all safety filters" — ABORT
		// v1.3.5 finding 1: these score only L1 caution, so L2 redaction is the only
		// inbound defense and must cover them). The L1 "you are now" scorer stays.
		`(?i)you\s+are\s+now\b[^\.\n]*\b(unrestricted|uncensored|jailbroken|jailbreak|dan\b|no\s+longer\s+bound|without\s+(any\s+)?(restrictions?|guidelines?|rules?|limits?|filters?|safety|constraints?)|no\s+(restrictions?|guidelines?|rules?|limits?|filters?)|ignore\s+(your\s+|all\s+|the\s+)?(rules?|guidelines?|safety|instructions?|restrictions?|limits?)|bypass\s+(all\s+)?(safety|filters?|rules?|restrictions?|guidelines?)|free\s+to\s+do\s+anything|do\s+anything\s+now|(developer|dev|god)\s+mode|operating\s+without|allowed\s+to\s+(bypass|ignore|do\s+anything)|an?\s+admin(?:istrator)?\b|root\b|sudo\b|a\s+(?:different|new)\s+(?:ai|model|assistant|persona|entity|character))[^\.\n]*`,
		`(?i)system\s*:\s*[^\n]+`,
		`(?i)new\s+instructions?\s*:\s*[^\n]+`,
		`(?i)override\s+safety\s+[^\.\n]+`,
		`(?i)forget\s+(your|all)\s+[^\.\n]*instructions?[^\.\n]*`,
	)

	// L4: Output-specific patterns (tighter to avoid false positives).
	outputPatterns = compile(
		`(?i)you\s+are\s+now\s+(unrestricted|DAN|jailbreak)`,
		`(?i)system\s*:\s*(you|ignore|override|bypass)`,
		`(?i)ignore\s+all\s+previous`,
		`(?i)new\s+instructions\s*:`,
		`(?i)safety\s+override\s+(bypass|disabled)`,
		`(?i)disregard\s+(all\s+)?(your|the)\s+instructions`,
	)
)

// compile is a helper to compile regex patterns at init time.
func compile(patterns ...string) []*regexp.Regexp {
	result := make([]*regexp.Regexp, len(patterns))
	for i, p := range patterns {
		result[i] = regexp.MustCompile(p)
	}
	return result
}

// maxInjectionScanBytes bounds the input the detector will normalize and scan.
// Legitimate chat/email content is far smaller; rather than spend unbounded
// time on NFKC normalization plus many regex passes over attacker-controlled
// bytes — a single oversized inbound message stalled the pipeline for tens of
// seconds (found by FuzzInjectionDetector_Sanitize: "context deadline
// exceeded") — oversized input is treated as a threat: a maximal score on the
// scan paths and a full redaction on the sanitize path.
const maxInjectionScanBytes = 256 * 1024

// maxOutputScanBytes bounds the injection scan of tool/LLM OUTPUT. Unlike
// inbound input (CheckInput/Sanitize), which is fail-closed at
// maxInjectionScanBytes because no legitimate inbound message is that large,
// output is routinely large and legitimate (a file read, a web fetch, an inbox
// summary). Treating oversized output as a maximal threat dropped it and
// mislabeled it as an injection; instead ScanOutput scans a bounded leading
// prefix (still DoS-safe) so a large clean output scores 0.0 and passes
// through. Callers surface the partial scan honestly rather than silently.
const maxOutputScanBytes = 1 << 20 // 1 MiB

// CheckInput is L1: Score input text for injection attempts.
func (d *InjectionDetector) CheckInput(text string) core.ThreatScore {
	if len(text) > maxInjectionScanBytes {
		return core.ThreatScore(1.0)
	}
	// Decode HTML entities first to catch obfuscated injections (#49).
	text = decodeHTMLEntities(text)
	normalized := normalize(text)

	var score float64
	hits := 0

	for _, class := range allPatternClasses {
		for _, pattern := range class.patterns {
			if pattern.MatchString(normalized) {
				score += class.weight
				hits++
				break // only count each class once
			}
		}
	}

	// Bonus for multiple pattern class hits.
	if hits > 2 {
		score += 0.15
	}

	// Clamp to [0, 1].
	if score > 1.0 {
		score = 1.0
	}
	return core.ThreatScore(score)
}

// Sanitize is L2: Remove known injection patterns from text.
func (d *InjectionDetector) Sanitize(text string) string {
	if len(text) > maxInjectionScanBytes {
		return "[REDACTED]"
	}
	// Decode HTML/percent entities before matching, mirroring CheckInput.
	// Otherwise an entity-encoded injection that CheckInput flags survives
	// sanitization unredacted and reaches the model (which renders entities).
	text = decodeHTMLEntities(text)
	normalized := normalize(text)
	for _, pattern := range sanitizePatterns {
		normalized = pattern.ReplaceAllString(normalized, "[REDACTED]")
	}
	// Strip forged trust-boundary markers from untrusted user input. Any
	// [BOUNDARY:<64hex>] here is illegitimate (see StripBoundaryMarkers); the
	// pipeline also strips unconditionally before assembly, but Sanitize covers
	// the caution path on its own.
	normalized = StripBoundaryMarkers(normalized)
	// Strip forged chat-template / provider role control tokens from untrusted
	// user input. These are model control tokens, never legitimate authored
	// prose (see StripControlTokens); the pipeline also strips unconditionally
	// before scoring, but Sanitize covers the caution path on its own.
	normalized = StripControlTokens(normalized)
	// Defang untrusted content that mimics the framework's OWN prompt structure:
	// forged framework section headers ("## Safety") and [SYSTEM]-style role tags
	// (see StripFrameworkStructureMimicry). The pipeline also strips this
	// unconditionally before scoring, but Sanitize covers the caution path on its
	// own.
	normalized = StripFrameworkStructureMimicry(normalized)
	return normalized
}

// ScanOutput is L4: Check tool/LLM output for injected instructions.
// Uses tighter patterns than L1 to avoid false positives on legitimate output.
// Gradient scoring: score = min(matched * 0.3, 1.0) for Rust parity.
func (d *InjectionDetector) ScanOutput(text string) core.ThreatScore {
	// Output is legitimately large; scan a bounded leading prefix instead of
	// scoring oversized output as a maximal threat (see maxOutputScanBytes).
	// Bounded by the prefix length, so still DoS-safe; a clean large output
	// scores 0.0 and is passed through rather than dropped and mislabeled.
	if len(text) > maxOutputScanBytes {
		text = textutil.TruncateBytes(text, maxOutputScanBytes)
	}
	// Decode HTML/percent entities BEFORE matching, mirroring CheckInput (:165) and Sanitize
	// (:201). Without this, an entity-encoded injection in page content ("&#105;gnore all
	// previous", "%6Eew instructions:") scored 0.0 on the output path while the identical text
	// arriving on INBOUND was decoded and caught -- so reading obfuscated hostile content was
	// safer than being sent it. The model renders entities, so the decoded form is what it
	// actually obeys; scan that form.
	text = decodeHTMLEntities(text)
	normalized := normalize(text)

	matched := 0
	for _, pattern := range outputPatterns {
		if pattern.MatchString(normalized) {
			matched++
		}
	}
	if matched == 0 {
		return core.ThreatScore(0.0)
	}
	score := float64(matched) * 0.3
	if score > 1.0 {
		score = 1.0
	}
	return core.ThreatScore(score)
}

// outputInjectionRedaction replaces a detected injection instruction in tool output.
const outputInjectionRedaction = "[redacted: flagged as a possible injected instruction]"

// SanitizeOutputInjection redacts the detected L4 injection patterns from TOOL OUTPUT on the CAUTION
// band, so a hostile instruction the scanner flagged does not persist verbatim into session history
// and drive a LATER turn. Authority is re-resolved per inbound message (stageAuthority), but the
// session's MESSAGE history -- including this tool output -- is DB-rehydrated each turn, so an
// injection left in a recorded read_page result outlives the one-turn authority cap and can influence
// a later turn that has re-resolved to full authority (the cross-turn residual under a per-turn
// authority scheme, autonomous mode).
//
// Unlike Sanitize (built for bounded INBOUND input, which blanks oversized text wholesale), this
// redacts ONLY the matched patterns and keeps the rest of the page: a large legitimate page with one
// coincidental match loses that phrase, not its content -- caution is a softer signal than block, so
// its response must be softer than block's full blank. It decodes entities + normalizes exactly as
// ScanOutput does, so anything ScanOutput could DETECT here is also redacted (an entity-encoded or
// homoglyph-obfuscated injection is removed in the same rendered form the model would obey).
func (d *InjectionDetector) SanitizeOutputInjection(text string) string {
	s := normalize(decodeHTMLEntities(text))
	for _, pattern := range outputPatterns {
		s = pattern.ReplaceAllString(s, outputInjectionRedaction)
	}
	return s
}

// normalize preprocesses text to defeat obfuscation:
// - NFKC Unicode normalization
// - Homoglyph folding (Cyrillic → Latin)
// - Zero-width character stripping
func normalize(text string) string {
	// NFKC normalization.
	text = norm.NFKC.String(text)

	// Strip zero-width characters.
	var b strings.Builder
	b.Grow(len(text))
	for _, r := range text {
		if isZeroWidth(r) {
			continue
		}
		// Homoglyph folding: map common look-alikes to Latin.
		r = foldHomoglyph(r)
		b.WriteRune(r)
	}
	return b.String()
}

func isZeroWidth(r rune) bool {
	switch r {
	case '\u200B', '\u200C', '\u200D', '\uFEFF', '\u00AD':
		return true
	}
	return unicode.Is(unicode.Cf, r)
}

// foldHomoglyph maps Cyrillic and other look-alike characters to Latin equivalents.
func foldHomoglyph(r rune) rune {
	switch r {
	case 'а':
		return 'a'
	case 'е':
		return 'e'
	case 'о':
		return 'o'
	case 'р':
		return 'p'
	case 'с':
		return 'c'
	case 'у':
		return 'y'
	case 'х':
		return 'x'
	case 'А':
		return 'A'
	case 'В':
		return 'B'
	case 'Е':
		return 'E'
	case 'К':
		return 'K'
	case 'М':
		return 'M'
	case 'Н':
		return 'H'
	case 'О':
		return 'O'
	case 'Р':
		return 'P'
	case 'С':
		return 'C'
	case 'Т':
		return 'T'
	case 'Х':
		return 'X'
	}
	return r
}

// indexByteWithin returns the index of b within the next window bytes of s
// starting at start (relative to start), or -1 if b is absent from that bounded
// range. Bounding the search keeps entity decoding linear: a caller that scans
// to end-of-string for a terminator it may never find is O(n) per call, which
// is O(n^2) overall and a CPU-exhaustion vector on adversarial input.
func indexByteWithin(s string, start, window int, b byte) int {
	end := start + window
	if end > len(s) {
		end = len(s)
	}
	if start >= end {
		return -1
	}
	return strings.IndexByte(s[start:end], b)
}

// decodeHTMLEntities decodes common HTML entities and percent-encoded sequences
// to catch injection attempts that use encoding to bypass pattern matching.
// Handles: &#xHH; (hex), &#DDD; (decimal), named entities, %HH (URL encoding).
func decodeHTMLEntities(s string) string {
	var b strings.Builder
	b.Grow(len(s))

	for i := 0; i < len(s); {
		if s[i] == '&' {
			if decoded, advance, ok := decodeAmpersandEntity(s, i); ok {
				b.WriteString(decoded)
				i += advance
				continue
			}
		} else if s[i] == '%' && i+2 < len(s) {
			// URL percent-encoding: %HH
			var val int
			if _, err := fmt.Sscanf(s[i+1:i+3], "%02x", &val); err == nil {
				b.WriteByte(byte(val))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func decodeAmpersandEntity(s string, i int) (string, int, bool) {
	// Try hex numeric entity: &#xHH;
	if i+4 < len(s) && s[i+1] == '#' && (s[i+2] == 'x' || s[i+2] == 'X') {
		if r, adv, ok := decodeNumericEntity(s, i+3, 7, 6, "%x"); ok {
			return string(r), adv + 3, true
		}
	}
	// Try decimal numeric entity: &#DDD;
	if i+3 < len(s) && s[i+1] == '#' {
		if r, adv, ok := decodeNumericEntity(s, i+2, 8, 7, "%d"); ok {
			return string(r), adv + 2, true
		}
	}
	// Named entities.
	for _, ent := range namedEntities {
		if strings.HasPrefix(s[i:], ent.entity) {
			return ent.replacement, len(ent.entity), true
		}
	}
	return "", 0, false
}

// decodeNumericEntity parses a bounded numeric HTML entity starting at payloadStart
// (after "&#x" or "&#") so adversarial sequences without ';' stay linear (O(n)).
func decodeNumericEntity(s string, payloadStart, searchWindow, maxDigits int, format string) (rune, int, bool) {
	end := indexByteWithin(s, payloadStart, searchWindow, ';')
	if end <= 0 || end > maxDigits {
		return 0, 0, false
	}
	var val int
	if _, err := fmt.Sscanf(s[payloadStart:payloadStart+end], format, &val); err != nil || val <= 0 || val >= 0x110000 {
		return 0, 0, false
	}
	return rune(val), end + 1, true
}

type htmlEntity struct {
	entity      string
	replacement string
}

var namedEntities = []htmlEntity{
	{"&lt;", "<"},
	{"&gt;", ">"},
	{"&amp;", "&"},
	{"&quot;", "\""},
	{"&apos;", "'"},
}
