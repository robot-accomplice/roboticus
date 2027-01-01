// preflight.go — `roboticus config preflight`: is the configured primary route actually usable
// RIGHT NOW?
//
// The daemon already runs this check at boot and prints it advisorily: a real user with fallbacks
// configured should not be refused a start because their local model is missing. A SOAK is the
// opposite case. There, a primary that silently falls through to a fallback does not degrade the
// run, it invalidates it -- the scorecard then measures a different model than the one named, and
// that is the phantom-failure class the harness exists to eliminate (KOP-93 (#326)).
//
// So the check is one implementation with two postures: advisory at boot, and fatal here under
// --strict. What must never happen is a second copy of the check drifting from the first.
package configcmd

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/llm"
)

var preflightStrict bool

var configPreflightCmd = &cobra.Command{
	Use:   "preflight",
	Short: "Check that the configured primary model route is usable right now",
	Long: "Reports whether the primary route can actually serve: a bundled model whose GGUF is on " +
		"disk, a local provider whose endpoint is listening, a named provider that is configured.\n\n" +
		"Advisory by default (prints findings, exits 0), matching the daemon's boot behaviour where " +
		"fallbacks make a missing primary a degradation rather than a failure. --strict exits " +
		"non-zero on any finding, which is what a soak or release gate wants: a run whose primary " +
		"silently fell through to a fallback measured a different model than the one it names.",
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}
		findings := llm.PreflightPrimaryModel(&cfg, llm.ArtifactExistsOnDisk, llm.LocalEndpointReachable)
		if len(findings) == 0 {
			fmt.Printf("primary route %q is usable.\n", cfg.Models.Primary)
			return nil
		}
		for _, f := range findings {
			fmt.Fprintf(os.Stderr, "PRIMARY PREFLIGHT: %s\n", f)
		}
		if preflightStrict {
			return fmt.Errorf("%d primary-route finding(s); refusing to proceed", len(findings))
		}
		return nil
	},
}

func init() {
	configPreflightCmd.Flags().BoolVar(&preflightStrict, "strict", false,
		"Exit non-zero on any finding (for soaks and release gates)")
}
