package mechanic

import (
	"context"
	"fmt"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

// DomainToolBloat is the stable name of the tool-surface-bloat self-healing domain.
const DomainToolBloat = "tool-bloat"

// toolBloatWindow is how many recent turns the tool-bloat conclusion aggregates.
const toolBloatWindow = 20

// toolBloatTopKKey is the Selection key for the single top_k-reduction proposal
// this domain ever emits. One item, so accept/decline is the whole domain; the
// domain applies wholesale (no selectiveRepairer).
const toolBloatTopKKey = "tool-bloat:top_k"

// toolBloatDomain reads recorded per-turn exposed-tool counts (turn_diagnostics.request_tools),
// CONCLUDES a sustained tool-surface bloat, RECOMMENDS reducing tool_search.top_k toward the
// lean base, and — only after operator confirmation — ACTS via the config-repair primitive.
// TierProposeOnly: a high tool count can be legitimate, so it never auto-applies; it proposes,
// and writes only when apply is confirmed.
type toolBloatDomain struct {
	store *db.Store
	cfg   *core.Config
	path  string
}

func (d toolBloatDomain) Name() string   { return DomainToolBloat }
func (d toolBloatDomain) Tier() RiskTier { return TierProposeOnly }

func (d toolBloatDomain) Repair(ctx context.Context, apply bool) (DomainReport, error) {
	report := DomainReport{Domain: d.Name(), Tier: d.Tier()}

	counts, err := d.store.RecentRequestToolCounts(ctx, toolBloatWindow)
	if err != nil {
		report.Err = err
		return report, err
	}

	rec := concludeToolBloat(counts, d.cfg.ToolSearch.TopK, core.LeanToolSearchTopK)
	if rec == nil {
		return report, nil // lean, or bloat not sustained: the quiet, common path.
	}
	report.Detail = *rec
	summary := fmt.Sprintf("%s: reduce tool_search.top_k %d -> %d (%s)",
		rec.Conclusion, rec.CurrentTopK, rec.ProposedTopK, rec.Evidence)

	if !apply {
		report.Proposed = []Action{{
			Key:      toolBloatTopKKey,
			Summary:  summary,
			Reversal: "decline the proposal; nothing is written until confirmed",
		}}
		return report, nil
	}

	// apply=true reaches here ONLY after the runner verified operator confirmation.
	backup, err := core.SetToolSearchTopK(d.path, rec.ProposedTopK)
	if err != nil {
		report.Err = err
		return report, err
	}
	report.Applied = []Action{{
		Summary:  summary,
		Reversal: "restore the backed-up config: " + backup,
	}}
	return report, nil
}
