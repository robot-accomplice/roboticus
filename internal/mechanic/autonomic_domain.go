// Code organization: the autonomic domain wires the pure CONCLUDE/RECOMMEND logic
// (autonomic.go) to real recorded state and the config-write ACT primitive, split by
// responsibility to honor the ~500-line cap.
package mechanic

import (
	"context"
	"encoding/json"
	"fmt"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/hostresources"
	"roboticus/internal/llm"
)

// DomainAutonomic is the stable name of the diagnostics-driven self-healing domain.
const DomainAutonomic = "autonomic"

// autonomicDiagnosisWindow is how many recent diagnostic rows the CONCLUDE step aggregates.
// A window, not all-time: a memory-pressure conclusion must reflect the host's RECENT
// behavior (a config change or freed RAM should let a past episode age out).
const autonomicDiagnosisWindow = 20

// autonomicCtxSizeKey is the Selection key for the single ctx_size-reduction
// proposal this domain ever emits. One item, so accept/decline is the whole
// domain; the domain applies wholesale (no selectiveRepairer).
const autonomicCtxSizeKey = "autonomic:ctx_size"

// autonomicDomain reads the RCA instrumentation the framework already records
// (turn_diagnostics), CONCLUDES a sustained memory-pressure pattern, RECOMMENDS a bounded
// ctx_size reduction, and — only after operator confirmation — ACTS via the config-repair
// primitive. It is TierProposeOnly: it rewrites the operator's persisted TOML, so it never
// auto-applies on the heartbeat; it proposes, and writes only when apply is confirmed.
type autonomicDomain struct {
	store *db.Store
	cfg   *core.Config
	path  string
}

func (d autonomicDomain) Name() string   { return DomainAutonomic }
func (d autonomicDomain) Tier() RiskTier { return TierProposeOnly }

func (d autonomicDomain) Repair(ctx context.Context, apply bool) (DomainReport, error) {
	report := DomainReport{Domain: d.Name(), Tier: d.Tier()}

	rows, err := d.store.RecentResourceDiagnoses(ctx, autonomicDiagnosisWindow)
	if err != nil {
		report.Err = err
		return report, err
	}
	diags, ramBytes := parseResourceDiagnoses(rows)

	// The effective window today: the operator knob if pinned, else the RAM-derived AUTO
	// value the sidecar is actually running (same core derivation the daemon launches with).
	effective := core.DeriveLocalChatHostCtxSize(d.cfg.Models.LocalChatHost.CtxSize, ramBytes)

	rec := concludeMemoryPressure(diags, effective)
	if rec == nil {
		return report, nil // healthy or nothing safe to reduce: the quiet, common path.
	}
	report.Detail = *rec
	summary := fmt.Sprintf("%s: reduce local_chat_host.ctx_size %d -> %d (%s)",
		rec.Conclusion, rec.CurrentCtxSize, rec.ProposedCtxSize, rec.Evidence)

	if !apply {
		report.Proposed = []Action{{
			Key:      autonomicCtxSizeKey,
			Summary:  summary,
			Reversal: "decline the proposal; nothing is written until confirmed",
		}}
		return report, nil
	}

	// apply=true reaches here ONLY after the runner verified operator confirmation
	// (TierProposeOnly). Back up + surgically pin the lower window; the change takes
	// effect on the next chat-sidecar restart.
	backup, err := core.SetLocalChatHostCtxSize(d.path, rec.ProposedCtxSize)
	if err != nil {
		report.Err = err
		return report, err
	}
	report.Applied = []Action{{
		Summary:  summary + " [restart the chat sidecar to apply]",
		Reversal: "restore the backed-up config: " + backup,
	}}
	return report, nil
}

// parseResourceDiagnoses maps raw diagnostic rows to the pure ResourceDiagnosis inputs and
// returns the most-recent non-zero total RAM seen (rows are newest-first, so the first
// populated snapshot is the current host RAM used to derive the AUTO context window).
func parseResourceDiagnoses(rows []db.ResourceDiagnosisRow) ([]ResourceDiagnosis, uint64) {
	diags := make([]ResourceDiagnosis, 0, len(rows))
	var ramBytes uint64
	for _, r := range rows {
		var snap hostresources.Snapshot
		if r.ResourceSnapshotJSON != "" {
			_ = json.Unmarshal([]byte(r.ResourceSnapshotJSON), &snap)
		}
		if ramBytes == 0 && snap.MemoryTotalBytes > 0 {
			ramBytes = snap.MemoryTotalBytes
		}
		diags = append(diags, ResourceDiagnosis{
			ResourceInstability: r.PrimaryDiagnosis == llm.DiagnosisLocalModelResourceInstability,
			SwapUsedPercent:     snap.SwapUsedPercent,
		})
	}
	return diags, ramBytes
}
