package core

import "strings"

// IsBareBinaryName reports whether name is a safe bare executable name: no path
// separators, no embedded/surrounding whitespace, and not a relative-dir token.
//
// The scoped CLI runner requires bare names on BOTH sides — the requested binary
// and every stored allowlist entry — so a path can never smuggle past the
// allowlist (e.g. "/usr/bin/x", "./x") or a whitespace-bearing entry ("cargo
// build") become a confusing or exploitable mismatch. Single source of truth so
// the runtime check and the storage-read validation can't drift.
func IsBareBinaryName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	if strings.ContainsAny(name, `/\`) {
		return false
	}
	if strings.ContainsAny(name, " \t\n\r\f\v") {
		return false
	}
	return true
}
