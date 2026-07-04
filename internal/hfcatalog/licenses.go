package hfcatalog

import "strings"

// permissiveLicenses are the SPDX ids the bundled runtime treats as clean — the same
// permissive family the STATIC catalog is hand-curated to (Apache-2.0 / MIT and friends).
// The dynamic HF discovery path filters to these so a live search carries the static
// catalog's clean-license guarantee instead of offering any GGUF regardless of terms.
// Deliberately tight: only clearly-permissive licenses; copyleft / bespoke model licenses
// (llama2, gemma, ...) and unknown/absent licenses are excluded (conservative — the
// guarantee requires a KNOWN permissive license, not the absence of a restrictive one).
var permissiveLicenses = map[string]bool{
	"apache-2.0":   true,
	"mit":          true,
	"bsd-2-clause": true,
	"bsd-3-clause": true,
	"isc":          true,
	"mpl-2.0":      true,
	"unlicense":    true,
	"cc0-1.0":      true,
	"zlib":         true,
}

// NormalizeLicense lowercases + trims an SPDX-ish license id for comparison.
func NormalizeLicense(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// IsPermissiveLicense reports whether an SPDX id is in the permissive set. Unknown or empty
// is false — the clean-license guarantee requires a known permissive license.
func IsPermissiveLicense(spdx string) bool { return permissiveLicenses[NormalizeLicense(spdx)] }

// licenseFromTags extracts the SPDX license from HF model tags (HF encodes it as a
// "license:<spdx>" tag). Returns "" when no license tag is present.
func licenseFromTags(tags []string) string {
	for _, t := range tags {
		if rest, ok := strings.CutPrefix(NormalizeLicense(t), "license:"); ok {
			return strings.TrimSpace(rest)
		}
	}
	return ""
}
