// apply_result.go — flat per-item projection of a mechanic apply pass.
//
// The mechanic apply is per-item resilient: each proposal is applied
// independently and a single failure is recorded rather than aborting the batch.
// DomainReport carries that outcome but is awkward to render directly — its Err is
// unexported (json:"-") and its Detail is an `any` — so this file defines a flat,
// JSON-stable projection that carries exactly what the CLI renders and the --json
// surface emits: per-domain applied/failed actions (each with its reason) plus the
// applied/failed counts.
package mechanic

// ApplyDomainResult is one domain's applied + failed outcomes. It reuses Action
// (Summary/Reversal/Error are all JSON-stable) so failure reasons render and
// serialize cleanly.
type ApplyDomainResult struct {
	Domain  string   `json:"domain"`
	Applied []Action `json:"applied,omitempty"`
	Failed  []Action `json:"failed,omitempty"`
}

// ApplyResult is the mechanic apply outcome the CLI renders: the per-domain
// projection plus the flat applied/failed counts the summary line reports.
type ApplyResult struct {
	Domains      []ApplyDomainResult `json:"domains"`
	AppliedCount int                 `json:"applied"`
	FailedCount  int                 `json:"failed"`
}

// SummarizeApply projects a MechanicReport into the control-channel ApplyResult.
// Only domains that applied or failed something are included (a domain that
// proposed nothing on apply is noise). It is a pure, deterministic transform.
func SummarizeApply(rep MechanicReport) ApplyResult {
	out := ApplyResult{}
	for _, d := range rep.Domains {
		failed := d.Failed
		// Fold a domain-level error that recorded no per-item failure into a synthetic
		// failed action, so a domain that hard-failed before recording any item still
		// surfaces (never a silent no-op) in both the CLI render and the --json control
		// surface. Domains that already recorded a per-item Failed for their error (e.g.
		// security's chmod) are left as-is — no double-reporting.
		if d.Err != nil && len(failed) == 0 {
			failed = []Action{{Summary: "repair failed", Error: d.Err.Error()}}
		}
		if len(d.Applied) == 0 && len(failed) == 0 {
			continue
		}
		out.Domains = append(out.Domains, ApplyDomainResult{
			Domain:  d.Domain,
			Applied: d.Applied,
			Failed:  failed,
		})
		out.AppliedCount += len(d.Applied)
		out.FailedCount += len(failed)
	}
	return out
}
