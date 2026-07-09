// Code organization: this file is part of package updatecmd, split from
// update.go by responsibility to honor the ~500-line file cap.

package updatecmd

import (
	"strconv"
	"strings"
)

func normalizeVersion(v string) string {
	return strings.TrimPrefix(strings.TrimSpace(v), "v")
}

// hasNumericBase reports whether a version base's first dotted segment is an
// integer (a real semver base like "1.5.0"), distinguishing it from a dev/source
// build base like "dev" (as in the "dev-<sha>" stamp a `go build` produces).
func hasNumericBase(base string) bool {
	first, _, _ := strings.Cut(base, ".")
	_, err := strconv.Atoi(first)
	return err == nil
}

// isDevBuild reports whether a version string is a dev/source build (its base is
// not a numeric semver, e.g. "dev-8605c0b3"). A dev build must upgrade to a real
// release, never report itself already up to date.
func isDevBuild(v string) bool {
	base, _, _ := strings.Cut(normalizeVersion(v), "-")
	return !hasNumericBase(base)
}

func compareVersions(a, b string) int {
	a = normalizeVersion(a)
	b = normalizeVersion(b)
	if a == b {
		return 0
	}

	// Split the SemVer base (major.minor.patch) from any prerelease suffix
	// ("1.1.2-dev.<sha>" -> base "1.1.2", prerelease "dev.<sha>"). Base segments
	// dominate the ordering; the prerelease suffix only breaks ties on an equal
	// base.
	aBase, aPre, aHasPre := strings.Cut(a, "-")
	bBase, bPre, bHasPre := strings.Cut(b, "-")

	// A build whose base is not a numeric semver (a source build stamped
	// "dev-<sha>", base "dev") is a dev build and is OLDER than any real release,
	// so `upgrade` replaces it with the release. Without this, comparing base
	// "dev" against "1.5.0" falls through to a lexical compare where "dev" > "1"
	// (ASCII 'd' > '1'), ranking the dev build ABOVE the release and reporting it
	// already up to date (the bug that stranded a source build on an old commit).
	aDev := !hasNumericBase(aBase)
	bDev := !hasNumericBase(bBase)
	if aDev != bDev {
		if aDev {
			return -1
		}
		return 1
	}

	if c := compareDottedParts(aBase, bBase); c != 0 {
		return c
	}

	// Equal base versions. Per SemVer a prerelease precedes its release:
	// "1.1.2-dev" < "1.1.2". A build carrying a "-..." suffix (a local/dev build)
	// is therefore OLDER than the bare release of the same base, so `upgrade`
	// will replace a dev build with the real release instead of treating it as
	// already up to date.
	switch {
	case !aHasPre && !bHasPre:
		return 0
	case !aHasPre:
		return 1
	case !bHasPre:
		return -1
	default:
		return compareDottedParts(aPre, bPre)
	}
}

// compareDottedParts compares two dot-separated version segments, comparing each
// part numerically when both sides are integers and lexically otherwise, with
// missing trailing parts treated as "0" so "1.0" == "1.0.0".
func compareDottedParts(a, b string) int {
	if a == b {
		return 0
	}
	aParts := strings.Split(a, ".")
	bParts := strings.Split(b, ".")
	maxLen := len(aParts)
	if len(bParts) > maxLen {
		maxLen = len(bParts)
	}
	for i := 0; i < maxLen; i++ {
		aPart := "0"
		bPart := "0"
		if i < len(aParts) {
			aPart = aParts[i]
		}
		if i < len(bParts) {
			bPart = bParts[i]
		}
		aNum, aErr := strconv.Atoi(aPart)
		bNum, bErr := strconv.Atoi(bPart)
		if aErr == nil && bErr == nil {
			switch {
			case aNum < bNum:
				return -1
			case aNum > bNum:
				return 1
			default:
				continue
			}
		}
		switch {
		case aPart < bPart:
			return -1
		case aPart > bPart:
			return 1
		}
	}
	return 0
}
