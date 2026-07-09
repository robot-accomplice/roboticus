package mechanic

import "testing"

// TestReportableDomains_ExcludesAutoApplyDatabase pins the safety invariant for
// `mechanic check`: the read-only report runs the propose-only domains and MUST
// NOT include the auto-apply database domain — RunMechanic always applies an
// auto-apply domain (shouldApply returns true for TierAutoApply regardless of
// Apply), so listing database here would make a read-only check silently VACUUM/
// prune the live DB.
func TestReportableDomains_ExcludesAutoApplyDatabase(t *testing.T) {
	got := map[string]bool{}
	for _, d := range ReportableDomains() {
		if d == DomainDatabase {
			t.Fatal("ReportableDomains must exclude the auto-apply database domain (a read-only check must never mutate)")
		}
		got[d] = true
	}
	for _, want := range []string{
		DomainConfig, DomainWorkspace, DomainPluginsSkills, DomainSecurity, DomainAutonomic, DomainDisk,
	} {
		if !got[want] {
			t.Fatalf("ReportableDomains missing propose-only domain %q", want)
		}
	}
}
