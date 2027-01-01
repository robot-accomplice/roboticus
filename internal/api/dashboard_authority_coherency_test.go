package api

import (
	"reflect"
	"regexp"
	"strings"
	"testing"

	"roboticus/internal/core"
)

// The dashboard SPA hardcodes the authority/ceiling dropdown vocab as JS arrays
// (authLevels, ceilLevels) with a "keep in sync with the Go source" comment. That
// manual sync is exactly the drift the C4 finding flagged: the UI offering a value
// the validator rejects was the Windows config-brick root cause. These tests turn
// the comment into a BUILD-TIME forcing function — the SPA arrays must equal the
// single Go source, so a divergence breaks the build instead of shipping a dashboard
// that offers invalid (or retired-alias) vocab.

// spaEnumTokens extracts the first-element tokens of a `var <name> = [['X',...],...]`
// array in the embedded dashboard HTML, in order.
func spaEnumTokens(t *testing.T, name string) []string {
	t.Helper()
	marker := "var " + name + " = ["
	i := strings.Index(dashboardHTML, marker)
	if i < 0 {
		t.Fatalf("dashboard SPA: %q array not found", name)
	}
	rest := dashboardHTML[i+len(marker):]
	end := strings.Index(rest, "];")
	if end < 0 {
		t.Fatalf("dashboard SPA: %q array not terminated", name)
	}
	re := regexp.MustCompile(`\['([A-Za-z]+)'`)
	var out []string
	for _, m := range re.FindAllStringSubmatch(rest[:end], -1) {
		out = append(out, m[1])
	}
	if len(out) == 0 {
		t.Fatalf("dashboard SPA: %q array had no parseable tokens", name)
	}
	return out
}

func TestDashboardAuthorityDropdownMatchesCoreSource(t *testing.T) {
	if got, want := spaEnumTokens(t, "authLevels"), core.SettableAuthorityNames(); !reflect.DeepEqual(got, want) {
		t.Errorf("dashboard authLevels must equal core.SettableAuthorityNames();\n got=%v\nwant=%v", got, want)
	}
}

func TestDashboardCeilingDropdownMatchesCoreSource(t *testing.T) {
	if got, want := spaEnumTokens(t, "ceilLevels"), core.ValidThreatCautionCeilings(); !reflect.DeepEqual(got, want) {
		t.Errorf("dashboard ceilLevels must equal core.ValidThreatCautionCeilings();\n got=%v\nwant=%v", got, want)
	}
}
