package mechanic

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/hostresources"
	"roboticus/internal/llm"
)

// DomainModelFit is the stable name of the advisory local-model right-sizing domain.
const DomainModelFit = "model-fit"

// modelFitWindow is how many recent diagnostic rows the available-RAM median aggregates.
const modelFitWindow = 20

// modelFitDomain reads the MEASURED available RAM (turn_diagnostics resource snapshots) and the
// pinned local model's footprint, and RECOMMENDS switching to a model that fits how the box is
// ACTUALLY used (contended), closing the model-selection half of the autonomic loop. It is
// ADVISORY (report-only): a model switch is a multi-GB download + sidecar restart done via the
// Models UX, not something the mechanic auto-applies — so it only ever proposes.
type modelFitDomain struct {
	store *db.Store
	cfg   *core.Config
}

func (d modelFitDomain) Name() string   { return DomainModelFit }
func (d modelFitDomain) Tier() RiskTier { return TierProposeOnly }

func (d modelFitDomain) Repair(ctx context.Context, _ bool) (DomainReport, error) {
	report := DomainReport{Domain: d.Name(), Tier: d.Tier()}

	// Only size the bundled LocalChatHost GGUF when the bundled chat host is active.
	// When LocalChatHost.Enable is false and models.primary points to an external
	// provider (e.g. llama-cpp/... or a cloud route), LocalChatHost.GGUF is a dormant
	// leftover and must not emit misleading downsize advisories against live RAM.
	primary := strings.TrimSpace(d.cfg.Models.Primary)
	if !d.cfg.Models.LocalChatHost.Enable && primary != "" &&
		primary != core.DefaultPrimaryModel() &&
		primary != "bundled-local" &&
		!strings.HasPrefix(primary, "bundled-llama.cpp/") {
		return report, nil
	}

	// The pinned local model's footprint. No pinned GGUF with a known size (cloud-only, or
	// an un-sized manual pin) => nothing to size against.
	g := d.cfg.Models.LocalChatHost.GGUF
	currentFootprint := llm.EstimatedFootprintForSize(g.Size)
	if currentFootprint == 0 {
		return report, nil
	}

	rows, err := d.store.RecentResourceDiagnoses(ctx, modelFitWindow)
	if err != nil {
		report.Err = err
		return report, err
	}
	snaps := make([]hostresources.Snapshot, 0, len(rows))
	for _, r := range rows {
		if r.ResourceSnapshotJSON == "" {
			continue
		}
		var s hostresources.Snapshot
		if json.Unmarshal([]byte(r.ResourceSnapshotJSON), &s) == nil {
			snaps = append(snaps, s)
		}
	}
	median := medianAvailableBytes(snaps)
	if median == 0 {
		return report, nil // not enough measured samples yet.
	}

	rec := concludeModelFit(currentFootprint, currentModelLabel(g), median, currentModelIsMoE(g))
	if rec == nil {
		return report, nil // right-sized for how the box is used.
	}
	report.Detail = *rec
	report.Proposed = []Action{{
		Summary: fmt.Sprintf("%s. Switch the local chat model to %s (%s). %s",
			rec.Conclusion, rec.RecommendedID, rec.RecommendedLabel, rec.Evidence),
		Reversal: "advisory only; switch via the Models page or `roboticus models install`, which downloads + pins + restarts",
	}}
	return report, nil
}

// currentModelLabel resolves a human label for the pinned GGUF: its catalog label when it maps
// to a curated model, else its file name.
func currentModelLabel(g core.GGUFSpecConfig) string {
	for _, m := range llm.ChatCatalog() {
		if m.GGUF.File == g.File && m.GGUF.Repo == g.Repo {
			return m.Label
		}
	}
	if g.File != "" {
		return g.File
	}
	return "the pinned model"
}

// currentModelIsMoE reports whether the pinned model is a mixture-of-experts, which is the case
// where a file-size-derived footprint carries no information (see concludeModelFit).
//
// It reads the catalog's ActiveParamsBillions, the field that already exists because a MoE
// separates footprint from speed. An unrecognised pinned model reads as dense, which is the
// conservative direction: the advice still runs, and a wrong MoE guess would silence a
// recommendation the operator should see.
func currentModelIsMoE(g core.GGUFSpecConfig) bool {
	for _, m := range llm.ChatCatalog() {
		if m.GGUF.File == g.File && m.GGUF.Repo == g.Repo {
			return m.ActiveParamsBillions > 0
		}
	}
	return false
}
