package daemon

import (
	"fmt"
	"os"

	"roboticus/internal/llm"
)

// preflightPrimaryModel checks, at startup, that the configured primary route is
// actually usable and surfaces any problem LOUDLY on stderr — which, unlike the
// zerolog logger, is not suppressed during boot, so the operator sees it at
// startup rather than discovering it as silently-degraded turns. It caught two
// real prod failures: a primary naming a bundled GGUF absent from disk (falls
// through to cloud every turn) and a primary naming a local endpoint that is not
// listening (stalls every turn to the per-provider timeout). Advisory by design:
// boot continues on fallbacks rather than refusing to start.
func (b *daemonBuilder) preflightPrimaryModel() {
	for _, w := range llm.PreflightPrimaryModel(b.cfg, llm.ArtifactExistsOnDisk, llm.LocalEndpointReachable) {
		fmt.Fprintf(os.Stderr, "\n⚠️  PRIMARY PREFLIGHT: %s\n", w)
	}
}
