// Package operatorcmd provides the `roboticus operator` command group for
// managing the operator identity (security.operator_sender_ids). `operator
// claim` is the host-anchored onboarding capture: the person running the CLI is
// the operator, so it detects their channel identities from session history and
// records them as operator-level — no manual ID-hunting, no channel-hijack risk.
package operatorcmd

import (
	"context"
	"fmt"
	"os"
	"strings"

	toml "github.com/pelletier/go-toml/v2"
	"github.com/spf13/cobra"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/operator"
)

// Commands returns the operator command group for registration in root.
func Commands() []*cobra.Command {
	opCmd := &cobra.Command{
		Use:   "operator",
		Short: "Manage the operator identity (who the agent treats as its owner)",
	}
	opCmd.AddCommand(newOperatorClaimCmd())
	return []*cobra.Command{opCmd}
}

func newOperatorClaimCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "claim",
		Short: "Recognize your own channel as the operator (grants operator authority)",
		Long: "Detects your channel identities from session history and records them " +
			"in security.operator_sender_ids so the agent treats your channel as its " +
			"operator/owner. Run on the host (host access is the trust anchor). Pass " +
			"--id to claim a specific sender/chat id explicitly.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			id, _ := cmd.Flags().GetString("id")
			return runOperatorClaim(cmd.Context(), id)
		},
	}
	cmd.Flags().String("id", "", "specific sender/chat id to claim (skips auto-detection)")
	return cmd
}

func runOperatorClaim(ctx context.Context, explicitID string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return err
	}

	claimID := strings.TrimSpace(explicitID)
	if claimID == "" {
		claimID, err = detectOperatorID(ctx, cfg)
		if err != nil {
			return err
		}
	}

	merged, already := mergeSenderID(cfg.Security.OperatorSenderIDs, claimID)
	if already {
		fmt.Printf("Operator identity already includes %q; no change.\n", claimID)
		return nil
	}

	if err := writeOperatorSenderIDs(merged); err != nil {
		return err
	}
	fmt.Printf("Recorded operator identity %q (security.operator_sender_ids).\n", claimID)
	fmt.Println("Restart the daemon for it to take effect: roboticus service restart")
	return nil
}

// detectOperatorID opens the store, ranks channel identities from session
// history, and returns the dominant one. It refuses to guess when the result is
// ambiguous (more than one strong candidate) — the operator passes --id then.
func detectOperatorID(ctx context.Context, cfg core.Config) (string, error) {
	dbPath := cfg.Database.Path
	if dbPath == "" {
		dbPath = core.DefaultConfig().Database.Path
	}
	store, err := db.Open(dbPath)
	if err != nil {
		return "", fmt.Errorf("open database: %w", err)
	}
	defer func() { _ = store.Close() }()

	candidates, err := operator.DetectCandidates(ctx, store, cfg.Agent.ID)
	if err != nil {
		return "", fmt.Errorf("detect operator candidates: %w", err)
	}
	if len(candidates) == 0 {
		return "", fmt.Errorf("no channel identity found in session history; message the agent from your channel first, or pass --id")
	}
	if len(candidates) > 1 && candidates[0].Sessions == candidates[1].Sessions {
		fmt.Println("Multiple channel identities found; rerun with --id <id>:")
		for _, c := range candidates {
			fmt.Printf("  %s:%s  (%d sessions, last %s)\n", c.Platform, c.SenderID, c.Sessions, c.LastActive)
		}
		return "", fmt.Errorf("ambiguous operator identity; pass --id")
	}
	top := candidates[0]
	fmt.Printf("Detected operator identity: %s:%s (%d sessions).\n", top.Platform, top.SenderID, top.Sessions)
	return top.SenderID, nil
}

// mergeSenderID appends id to ids if absent, returning the new slice and whether
// it was already present.
func mergeSenderID(ids []string, id string) ([]string, bool) {
	for _, existing := range ids {
		if existing == id {
			return ids, true
		}
	}
	return append(append([]string{}, ids...), id), false
}

// writeOperatorSenderIDs persists security.operator_sender_ids to the effective
// config TOML through the authority-gated write path (this IS an authority
// mutation; running `operator claim` is the operator's explicit consent).
func writeOperatorSenderIDs(ids []string) error {
	path, err := cmdutil.EffectiveConfigPathAbs()
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read config %s: %w", path, err)
	}
	var tree map[string]any
	if err := toml.Unmarshal(raw, &tree); err != nil {
		return fmt.Errorf("parse config: %w", err)
	}
	sec, ok := tree["security"].(map[string]any)
	if !ok || sec == nil {
		sec = map[string]any{}
	}
	sec["operator_sender_ids"] = ids
	tree["security"] = sec
	newRaw, err := toml.Marshal(tree)
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	if _, err := core.WriteConfigRawToPathWithOptions(path, newRaw, core.ConfigPatchOptions{AllowAuthorityMutation: true}); err != nil {
		return err
	}
	return nil
}
