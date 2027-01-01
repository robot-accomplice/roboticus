package mechanic

import (
	"context"
	"strings"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// stubEmbedderTier replaces the buildEmbedder seam with one that returns a fixed tier, so the
// check can be exercised without standing up a real embedder (which does network I/O). The
// original is restored on cleanup.
func stubEmbedderTier(t *testing.T, tier llm.EmbeddingTier) {
	t.Helper()
	orig := buildEmbedder
	buildEmbedder = func(context.Context, *core.Config, time.Duration) (*llm.EmbeddingClient, llm.EmbeddingTier) {
		return nil, tier
	}
	t.Cleanup(func() { buildEmbedder = orig })
}

// WHY: this is the finding the task exists for. An embedder that has silently dropped to the
// n-gram floor while a semantic one is configured must become an ACTIONABLE finding that names the
// exact remediation command, not stay invisible until recall quietly runs at lexical-floor
// strength. The live tier is fallback-with-a-detail: a configured semantic embedder degraded.
func TestCheckEmbedderTier_ReportsTheSilentDropToTheNgramFloor(t *testing.T) {
	stubEmbedderTier(t, llm.EmbeddingTier{
		Mode:   llm.EmbedModeFallback,
		Detail: "bundled-embedder unavailable: connection refused",
	})

	cfg := core.DefaultConfig()
	d := capabilityDomain{cfg: &cfg}
	var report DomainReport
	var analysis CapabilityAnalysis
	d.checkEmbedderTier(context.Background(), &report, &analysis)

	if len(report.Proposed) != 1 {
		t.Fatalf("want one finding for the embedder on the n-gram floor, got %+v", report.Proposed)
	}
	got := report.Proposed[0]
	if !strings.Contains(got.Remediation, "roboticus models provision-embedder") {
		t.Errorf("remediation = %q, want it to name `roboticus models provision-embedder`", got.Remediation)
	}
	if !strings.Contains(strings.ToLower(got.Remediation), "daemon") {
		t.Errorf("remediation = %q, want it to name the daemon as a cause: the bundled embedder sidecar is "+
			"hosted by the daemon, so a standalone check with the daemon down sees this same fallback tier "+
			"and provision-embedder alone would send the operator down the wrong path", got.Remediation)
	}
	if !strings.Contains(strings.ToLower(got.Summary), "lexical-floor") {
		t.Errorf("summary = %q, want it to say recall runs at lexical-floor strength", got.Summary)
	}
	if !strings.Contains(got.Summary, "connection refused") {
		t.Errorf("summary = %q, want it to carry the tier Detail so the operator sees WHY it fell back", got.Summary)
	}
	if !analysis.EmbedderChecked {
		t.Errorf("EmbedderChecked = false, want true: the check ran and found a problem")
	}
}

// WHY: a box actually SERVING the semantic tier must produce no finding, and must record that it
// was checked and found healthy. This is the just-rebound box the live-tier authority protects:
// even if old floor rows still sit in the embeddings table, a live semantic tier is not flagged.
func TestCheckEmbedderTier_ReportsNothingWhenTheSemanticTierIsLive(t *testing.T) {
	stubEmbedderTier(t, llm.EmbeddingTier{
		Mode:     llm.EmbedModeProvider,
		Provider: "bundled-embedder",
		Model:    "nomic-embed-text",
	})

	cfg := core.DefaultConfig()
	d := capabilityDomain{cfg: &cfg}
	var report DomainReport
	var analysis CapabilityAnalysis
	d.checkEmbedderTier(context.Background(), &report, &analysis)

	if len(report.Proposed) != 0 {
		t.Fatalf("the semantic tier is live, want no finding; got %+v", report.Proposed)
	}
	if !analysis.EmbedderChecked {
		t.Errorf("EmbedderChecked = false, want true: the check ran even when it found nothing wrong")
	}
}

// WHY: checkEmbedderTier is exercised directly by the tests above, but production never calls it
// directly -- capabilityDomain.Repair wires it in alongside every other capability check. A test
// suite that only ever calls checkEmbedderTier would stay green even if that wiring were deleted,
// which would let the mechanic silently stop checking the embedder in the real Repair path this
// package actually runs. This test drives Repair end-to-end so the wiring itself is pinned, not
// just the check's own logic.
func TestCapability_RepairReportsTheEmbedderFindingEndToEnd(t *testing.T) {
	stubEmbedderTier(t, llm.EmbeddingTier{
		Mode:   llm.EmbedModeFallback,
		Detail: "bundled-embedder unavailable: connection refused",
	})

	store, cfg, ctx := capabilityFixture(t, 0)

	report, err := (capabilityDomain{store: store, cfg: cfg}).Repair(ctx, false)
	if err != nil {
		t.Fatalf("repair: %v", err)
	}
	a := report.Detail.(CapabilityAnalysis)
	if !a.EmbedderChecked {
		t.Errorf("EmbedderChecked = false, want true: Repair must run the embedder-tier check")
	}

	const wantRemediation = "roboticus models provision-embedder"
	found := false
	for _, act := range report.Proposed {
		if strings.Contains(act.Remediation, wantRemediation) {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("Repair's Proposed actions do not include the embedder finding (remediation naming %q); got %+v",
			wantRemediation, report.Proposed)
	}
}

// WHY (standard 3): when no embedder is configured at all, the n-gram floor is the intended tier,
// not a degradation of a semantic one. The check must DECLINE rather than report a problem nobody
// has. A configured-but-degraded fallback carries a Detail; a no-embedder fallback does not, which
// is how the two are told apart.
func TestCheckEmbedderTier_DeclinesWhenNoEmbedderIsConfigured(t *testing.T) {
	stubEmbedderTier(t, llm.EmbeddingTier{Mode: llm.EmbedModeFallback})

	cfg := core.DefaultConfig()
	d := capabilityDomain{cfg: &cfg}
	var report DomainReport
	var analysis CapabilityAnalysis
	d.checkEmbedderTier(context.Background(), &report, &analysis)

	if len(report.Proposed) != 0 {
		t.Fatalf("no embedder is configured, want no finding; got %+v", report.Proposed)
	}
	if analysis.EmbedderChecked {
		t.Errorf("EmbedderChecked = true, want false: the check declined because the n-gram floor is the configured intent")
	}
}

// WHY (KOP-457): in the daemon this check runs on every maintenance tick (60s by default). Each
// buildEmbedder call sends a validation embed to the sidecar and logs "bundled embedder validated;
// bound semantic tier", so loyd logged that line 2,701 times while healthy. The daemon already
// holds the live tier, kept current by the sidecar supervisor, the runtime rebind watcher and
// reprovision. When the caller supplies it, the check must read it and must not probe.
func TestCheckEmbedderTier_UsesTheSuppliedLiveTierWithoutProbing(t *testing.T) {
	probes := 0
	orig := buildEmbedder
	buildEmbedder = func(context.Context, *core.Config, time.Duration) (*llm.EmbeddingClient, llm.EmbeddingTier) {
		probes++
		return nil, llm.EmbeddingTier{Mode: llm.EmbedModeProvider}
	}
	t.Cleanup(func() { buildEmbedder = orig })

	cfg := core.DefaultConfig()
	d := capabilityDomain{cfg: &cfg, liveEmbeddingTier: func() llm.EmbeddingTier {
		return llm.EmbeddingTier{Mode: llm.EmbedModeFallback, Detail: "runtime fallback to n-gram floor"}
	}}
	var report DomainReport
	var analysis CapabilityAnalysis
	for i := 0; i < 3; i++ {
		report = DomainReport{}
		d.checkEmbedderTier(context.Background(), &report, &analysis)
	}

	if probes != 0 {
		t.Errorf("buildEmbedder ran %d times; with a live tier supplied the check must not probe the sidecar", probes)
	}
	if len(report.Proposed) != 1 || !strings.Contains(report.Proposed[0].Summary, "runtime fallback") {
		t.Errorf("the verdict must come from the supplied live tier; got %+v", report.Proposed)
	}
}

// WHY: the CLI (`roboticus mechanic check`) has no live client, so without a supplied tier the check
// must still probe. Otherwise a standalone check could never see a degraded embedder.
func TestCheckEmbedderTier_ProbesWhenNoLiveTierIsSupplied(t *testing.T) {
	probes := 0
	orig := buildEmbedder
	buildEmbedder = func(context.Context, *core.Config, time.Duration) (*llm.EmbeddingClient, llm.EmbeddingTier) {
		probes++
		return nil, llm.EmbeddingTier{Mode: llm.EmbedModeProvider}
	}
	t.Cleanup(func() { buildEmbedder = orig })

	cfg := core.DefaultConfig()
	d := capabilityDomain{cfg: &cfg}
	d.checkEmbedderTier(context.Background(), &DomainReport{}, &CapabilityAnalysis{})
	if probes != 1 {
		t.Errorf("buildEmbedder ran %d times, want 1: without a live tier the check must probe", probes)
	}
}
