package mechanic

import (
	"encoding/json"
	"testing"
)

// TestSummarizeApply_ProjectsPerItemOutcomes proves the control-channel
// projection preserves per-domain applied/failed outcomes and their counts, so a
// daemon-routed apply renders identically to a local one. It also round-trips
// through JSON (the projection crosses the WS boundary) to catch any field that
// would not survive marshal/unmarshal.
func TestSummarizeApply_ProjectsPerItemOutcomes(t *testing.T) {
	rep := MechanicReport{Domains: []DomainReport{
		{
			Domain:  DomainPluginsSkills,
			Applied: []Action{{Summary: "skill a: retired", Reversal: "re-enable a"}},
			Failed:  []Action{{Summary: "skill b: retire failed", Error: "database is locked (5)"}},
		},
		{
			Domain:  DomainConfig,
			Applied: []Action{{Summary: "config: backed up", Reversal: "restore backup"}},
		},
	}}

	got := SummarizeApply(rep)
	if got.AppliedCount != 2 {
		t.Fatalf("AppliedCount = %d, want 2", got.AppliedCount)
	}
	if got.FailedCount != 1 {
		t.Fatalf("FailedCount = %d, want 1", got.FailedCount)
	}
	if len(got.Domains) != 2 {
		t.Fatalf("Domains = %d, want 2", len(got.Domains))
	}

	// JSON round-trip must preserve the failure reason (it renders to the operator).
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back ApplyResult
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	ps := findApplyDomain(t, back, DomainPluginsSkills)
	if len(ps.Failed) != 1 || ps.Failed[0].Error != "database is locked (5)" {
		t.Fatalf("failure reason lost across JSON round-trip: %+v", ps.Failed)
	}
}

func findApplyDomain(t *testing.T, r ApplyResult, domain string) ApplyDomainResult {
	t.Helper()
	for _, d := range r.Domains {
		if d.Domain == domain {
			return d
		}
	}
	t.Fatalf("domain %q not found in %+v", domain, r.Domains)
	return ApplyDomainResult{}
}
