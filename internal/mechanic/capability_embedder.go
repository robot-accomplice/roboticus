// capability_embedder.go -- the EMBEDDER-TIER half of the capability domain, split from
// capability_domain.go so the ~500-line file cap holds.
//
// The embedder can silently drop from the bundled 768-dim nomic semantic tier to the 128-dim
// n-gram lexical floor (the provider went unreachable, its model was never pulled, the daemon
// never provisioned it). When it does, memory recall and the pipeline's behavioral guards keep
// running -- just at lexical-floor strength, missing every paraphrase -- while /status and the CLI
// can still look fine. That is the invisible-until-it-costs-something failure this whole domain
// exists to end, and the fix already exists as `roboticus models provision-embedder`, so a missing
// semantic tier must be an actionable finding rather than a silent degradation.
//
// The verdict comes from the LIVE tier, not the configured one. In the daemon that is the tier the
// live client serves (Deps.LiveEmbeddingTier), read with no I/O. Without it (the CLI check),
// llm.BuildEmbedder resolves the provider AND (for a local embedder) reachability-probes it, so a
// configured semantic provider that is actually down reports the floor it is really serving. Reading config and assuming would
// re-introduce exactly the status-honesty bug the tier machinery was built to kill.

package mechanic

import (
	"context"
	"fmt"
	"time"

	"roboticus/internal/llm"
	"roboticus/internal/textutil"
)

// buildEmbedder is the seam over llm.BuildEmbedder. The real function stands up an embedder and
// does network I/O, which a unit test cannot; routing through a package-level var lets the test
// substitute a fixed tier while non-test code calls the real resolver.
var buildEmbedder = llm.BuildEmbedder

// embedderProbeTimeout bounds the live-tier probe. Unlike the daemon boot probe (daemon_phases.go),
// which tolerates a cold nomic model load ONCE at startup with a 30s budget, this probe runs on
// every CLI check against a sidecar that is normally already validated and warm (the daemon does
// not probe at all; it reads its live tier), so it does not need to wait out a cold load. It matches the other recurring
// capability probes (e.g. voice.whisperReadinessProbeTimeout) instead: short enough that a wedged
// sidecar cannot stall a heartbeat cycle, while a genuinely-down embedder still refuses the
// connection immediately, well inside this ceiling.
const embedderProbeTimeout = 2 * time.Second

// embedderDetailMaxBytes caps the tier Detail carried into the finding Summary, so a long
// provider-error string cannot bloat the report. Truncated rune-safely via textutil.TruncateBytes.
const embedderDetailMaxBytes = 200

// checkEmbedderTier reports an embedder that has silently dropped to the n-gram lexical floor while
// a semantic tier is configured.
//
// The live tier is the authority. Three outcomes:
//   - fallback WITH a Detail -- a configured semantic embedder degraded (unreachable / not
//     provisioned). This is the finding: propose `roboticus models provision-embedder`.
//   - provider -- the semantic tier is actually being served. Nothing to do; even a box whose
//     embeddings table still holds old floor rows is healthy the moment its live tier is semantic,
//     so it is NOT flagged. EmbedderChecked records that it was looked at and found sound.
//   - fallback with NO Detail -- no embedder is configured at all, so the n-gram floor is the
//     intended tier rather than a degradation. Decline (standard 3): report no problem nobody has,
//     and leave EmbedderChecked false to distinguish "never checked" from "checked, healthy".
func (d capabilityDomain) checkEmbedderTier(ctx context.Context, report *DomainReport, a *CapabilityAnalysis) {
	if d.cfg == nil {
		return
	}
	var tier llm.EmbeddingTier
	if d.liveEmbeddingTier != nil {
		// The caller holds the live client: read the tier it serves. Do not probe. A probe
		// sends a validation embed and logs a "bound" line on every heartbeat (KOP-457).
		tier = d.liveEmbeddingTier()
	} else {
		// No live client (the CLI check): probe. Bound the whole probe (the internal
		// reachability probe AND the runtime-version probe BuildEmbedder makes on the parent
		// ctx) so neither can hang the pass.
		probeCtx := ctx
		if embedderProbeTimeout > 0 {
			var cancel context.CancelFunc
			probeCtx, cancel = context.WithTimeout(ctx, embedderProbeTimeout)
			defer cancel()
		}
		_, tier = buildEmbedder(probeCtx, d.cfg, embedderProbeTimeout)
	}

	if tier.Mode == llm.EmbedModeFallback && tier.Detail == "" {
		// No embedder configured: the floor is the intended tier, not a drop from a semantic one.
		return
	}
	a.EmbedderChecked = true
	if tier.Mode == llm.EmbedModeProvider {
		// The configured semantic tier is live. Nothing to propose.
		return
	}

	// Configured for semantic strength but actually SERVING the n-gram floor: the silent drop.
	//
	// This same fallback tier is what a standalone `roboticus mechanic check` sees when the daemon
	// is simply DOWN: the bundled embedder sidecar is hosted BY the daemon, so with the daemon down
	// resolveBundledSidecar gets connection-refused and reports this exact fallback-with-Detail. The
	// embedder is not broken in that case, the daemon just is not running, and provision-embedder
	// would not start it. The remediation below names both causes, the same honest combined wording
	// llm.resolveBundledSidecar's own warning and cmd/admin/check.go's sibling primary-provider check
	// already use for this ambiguity, rather than assuming the daemon-context finding is the whole
	// story.
	detail := textutil.TruncateBytes(tier.Detail, embedderDetailMaxBytes)
	report.Proposed = append(report.Proposed, Action{
		Summary: fmt.Sprintf("the embedder has dropped to the n-gram lexical floor: memory recall and the pipeline's "+
			"behavioral guards are running at lexical-floor strength (semantic guards degraded) while status can still "+
			"look fine. Why it fell back: %s", detail),
		Remediation: "the bundled embedder sidecar is served by the daemon, so if the daemon is not running, start it " +
			"first; if the daemon IS running and the embedder is still on the n-gram floor, run " +
			"`roboticus models provision-embedder` to restore the bundled semantic (768-dim nomic) embedder. Until " +
			"resolved, recall and the guards run on the deterministic 128-dim n-gram floor, which misses paraphrases. " +
			"The provision names no secret and touches no stored vectors.",
	})
}
