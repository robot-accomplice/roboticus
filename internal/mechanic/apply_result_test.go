package mechanic

import (
	"encoding/json"
	"errors"
	"testing"
)

// TestSummarizeApply_FoldsDroppedDomainErr proves a domain that hard-failed before
// recording any applied/failed item still surfaces as a failed action instead of
// being silently dropped. Without the fold, a domain whose apply pass errors (e.g.
// security's ApplySecurityRepairs rewriting config, then failing) is skipped by the
// empty-domain filter and renders as a clean no-op — the operator never learns the
// finding is unresolved. This is the fail-loud contract at the apply boundary.
func TestSummarizeApply_FoldsDroppedDomainErr(t *testing.T) {
	rep := MechanicReport{Domains: []DomainReport{
		{Domain: DomainSecurity, Err: errors.New("chmod: read-only file system")},
	}}

	got := SummarizeApply(rep)
	if got.FailedCount != 1 {
		t.Fatalf("FailedCount = %d, want 1 (dropped domain Err must surface)", got.FailedCount)
	}
	d := findApplyDomain(t, got, DomainSecurity)
	if len(d.Failed) != 1 || d.Failed[0].Error != "chmod: read-only file system" {
		t.Fatalf("domain Err not folded into a failed action: %+v", d.Failed)
	}
}

// TestSummarizeApply_ErrWithRecordedFailureNotDoubled proves the fold does not
// double-report: a domain that already recorded a per-item Failed for its error
// (security's chmod path records both Applied TOML repairs and a Failed chmod) keeps
// exactly that one failure — the synthetic fold action is not added on top.
func TestSummarizeApply_ErrWithRecordedFailureNotDoubled(t *testing.T) {
	rep := MechanicReport{Domains: []DomainReport{{
		Domain:  DomainSecurity,
		Applied: []Action{{Summary: "sandbox: enabled"}},
		Failed:  []Action{{Summary: "config_file_permissions: restrict", Error: "operation not permitted"}},
		Err:     errors.New("operation not permitted"),
	}}}

	got := SummarizeApply(rep)
	if got.AppliedCount != 1 || got.FailedCount != 1 {
		t.Fatalf("counts = applied %d/failed %d, want 1/1 (no double-report)", got.AppliedCount, got.FailedCount)
	}
}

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
