// Package packcmd is the `roboticus pack` CLI surface: it inspects and updates the
// product-knowledge pack (the agent's reference knowledge) independently of a binary
// upgrade, so the running agent's knowledge can be refreshed on its own cadence.
package packcmd

import (
	"fmt"
	"path/filepath"

	"github.com/spf13/cobra"

	"roboticus/internal/core"
	"roboticus/internal/packupdate"
)

// Commands returns the `pack` command tree.
func Commands() []*cobra.Command {
	pack := &cobra.Command{
		Use:   "pack",
		Short: "Manage the product-knowledge pack (the agent's reference knowledge)",
		Long: "The product-knowledge pack is the source-backed knowledge the agent searches to " +
			"answer questions about Roboticus (configuration, capabilities, operations). It is versioned " +
			"and delivered independently of the binary release, so `roboticus pack update` can refresh it " +
			"without a full upgrade.",
	}
	pack.AddCommand(newStatusCmd(), newUpdateCmd())
	return []*cobra.Command{pack}
}

func packDir() string { return filepath.Join(core.ConfigDir(), "product-knowledge") }

func newStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show the installed product-knowledge pack version",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dir := packDir()
			v := packupdate.InstalledVersion(dir)
			if v == "" {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "No product-knowledge pack installed at %s.\nRun `roboticus pack update` to fetch it.\n", dir)
				return nil
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Product-knowledge pack %s installed at %s.\n", v, dir)
			return nil
		},
	}
}

func newUpdateCmd() *cobra.Command {
	var fromFile, sha, repo string
	cmd := &cobra.Command{
		Use:   "update",
		Short: "Fetch and install the latest product-knowledge pack (no binary upgrade needed)",
		Long: "Fetches the newest published pack release, SHA256-verifies it fail-closed, and installs it " +
			"atomically. Use --from-file to install a local tarball offline (with --sha).",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			from, to, err := packupdate.UpdatePack(cmd.Context(), packupdate.Options{
				DestDir:  packDir(),
				FromFile: fromFile,
				SHA:      sha,
				Repo:     repo,
			})
			if err != nil {
				return err
			}
			if from == to {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Product-knowledge pack already at %s (reinstalled).\n", to)
				return nil
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Product-knowledge pack updated: %s -> %s.\nRestart the daemon (`roboticus daemon stop` then start) to load it.\n", orNone(from), to)
			return nil
		},
	}
	cmd.Flags().StringVar(&fromFile, "from-file", "", "install a local pack tarball instead of fetching a release")
	cmd.Flags().StringVar(&sha, "sha", "", "expected SHA256 (hex) for --from-file")
	cmd.Flags().StringVar(&repo, "repo", "", "override the GitHub owner/repo to fetch pack releases from")
	return cmd
}

func orNone(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}
