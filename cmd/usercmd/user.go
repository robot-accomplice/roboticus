// Package usercmd provides the `roboticus user` command group: manage RBAC users,
// their channel identity bindings, and roles. A turn's authority is resolved from a
// bound user's role (internal/db RBAC + the daemon claim path), so these commands
// are how an operator grants or changes who the agent treats as operator/peer/
// external. Writes go through the store's serialized writer and append an audit row.
package usercmd

import (
	"context"
	"fmt"
	"os"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"roboticus/internal/db"
)

// Commands returns the `user` command group for registration in root.
func Commands() []*cobra.Command {
	userCmd := &cobra.Command{
		Use:   "user",
		Short: "Manage RBAC users, channel identity bindings, and roles",
	}
	userCmd.AddCommand(
		newCreateCmd(), newListCmd(), newShowCmd(),
		newBindCmd(), newUnbindCmd(), newRoleCmd(), newRemoveCmd(),
		newRolePolicyCmd(), newPresetsCmd(), newGrantPresetCmd(),
		newAdmittedChatsCmd(), newRevokeChatCmd(),
	)
	return []*cobra.Command{userCmd}
}

// newAdmittedChatsCmd lists the chats/groups onboarded in-chat via /admit (F18), with the
// admitting operator and timestamp — the operator surface the /admit reply points at.
func newAdmittedChatsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "admitted-chats <channel>",
		Short: "List chats/groups admitted in-chat via /admit (admitter + when)",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return withRBAC(func(ctx context.Context, r *db.RBACRepository) error {
				chats, err := r.ListAdmittedChats(ctx, args[0])
				if err != nil {
					return err
				}
				if len(chats) == 0 {
					fmt.Printf("No chats admitted in-chat for %q.\n", args[0])
					return nil
				}
				w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
				_, _ = fmt.Fprintln(w, "CHAT_ID\tADMITTED_BY\tWHEN")
				for _, c := range chats {
					_, _ = fmt.Fprintf(w, "%s\t%s\t%s\n", c.ChatID, c.AdmittedBy, c.CreatedAt)
				}
				return w.Flush()
			})
		},
	}
}

// newRevokeChatCmd revokes a chat/group admission (undoes /admit), audited.
func newRevokeChatCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "revoke-chat <channel> <chat_id>",
		Short: "Revoke a chat/group admission (undo /admit)",
		Args:  cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			return withRBAC(func(ctx context.Context, r *db.RBACRepository) error {
				if err := r.RevokeChatAdmission(ctx, args[0], args[1], cliActor()); err != nil {
					return err
				}
				fmt.Printf("Revoked admission for %s chat %s.\n", args[0], args[1])
				return nil
			})
		},
	}
}

// withRBAC opens the store, runs fn with an RBAC repository, and closes the store.
func withRBAC(fn func(ctx context.Context, r *db.RBACRepository) error) error {
	store, closeStore, err := cmdutil.OpenStore()
	if err != nil {
		return err
	}
	defer closeStore()
	return fn(context.Background(), db.NewRBACRepository(store))
}

// cliActor identifies the operator running the CLI, for the RBAC audit trail.
func cliActor() string {
	if u := os.Getenv("USER"); u != "" {
		return "cli:" + u
	}
	return "cli"
}

// validRole reports whether role is one the RBAC->authority mapping recognizes.
// Rejecting unknown input here is friendlier than silently flooring it at external.
func validRole(role string) bool {
	switch role {
	case core.RoleOperator, core.RolePeer, core.RoleExternal:
		return true
	}
	// A packaged preset name is also a valid role (it carries a code-defined authority).
	_, ok := core.RolePresetByName(role)
	return ok
}

func roleLabel(role string) string {
	if role == "" {
		return "(unassigned -> external)"
	}
	return role
}

func newCreateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "create <name>",
		Short: "Create an RBAC user",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return withRBAC(func(ctx context.Context, r *db.RBACRepository) error {
				id, err := r.CreateUser(ctx, args[0], cliActor())
				if err != nil {
					return err
				}
				fmt.Printf("Created user %q (id %s).\nBind a channel identity: roboticus user bind %s <channel> <sender_id>\n", args[0], id, id)
				return nil
			})
		},
	}
}

func newListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List RBAC users and their roles",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			return withRBAC(func(ctx context.Context, r *db.RBACRepository) error {
				users, err := r.ListUsers(ctx)
				if err != nil {
					return err
				}
				if len(users) == 0 {
					fmt.Println("No RBAC users. Create one: roboticus user create <name>")
					return nil
				}
				w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
				_, _ = fmt.Fprintln(w, "ID\tNAME\tROLE")
				for _, u := range users {
					_, _ = fmt.Fprintf(w, "%s\t%s\t%s\n", u.ID, u.Name, roleLabel(u.Role))
				}
				return w.Flush()
			})
		},
	}
}

func newShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show <id>",
		Short: "Show a user with its identity bindings",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return withRBAC(func(ctx context.Context, r *db.RBACRepository) error {
				u, bindings, found, err := r.ShowUser(ctx, args[0])
				if err != nil {
					return err
				}
				if !found {
					return fmt.Errorf("no user with id %q", args[0])
				}
				fmt.Printf("User %s  name=%q  role=%s\n", u.ID, u.Name, roleLabel(u.Role))
				if len(bindings) == 0 {
					fmt.Println("  (no channel bindings)")
					return nil
				}
				for _, b := range bindings {
					fmt.Printf("  bound: %s:%s\n", b.Channel, b.SenderID)
				}
				return nil
			})
		},
	}
}

func newBindCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "bind <id> <channel> <sender_id>",
		Short: "Bind a channel identity to a user",
		Args:  cobra.ExactArgs(3),
		RunE: func(_ *cobra.Command, args []string) error {
			return withRBAC(func(ctx context.Context, r *db.RBACRepository) error {
				if _, err := r.BindSender(ctx, args[0], args[1], args[2], cliActor()); err != nil {
					return err
				}
				fmt.Printf("Bound %s:%s to user %s.\n", args[1], args[2], args[0])
				return nil
			})
		},
	}
}

func newUnbindCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "unbind <id> <channel> <sender_id>",
		Short: "Remove a channel identity binding from a user",
		Args:  cobra.ExactArgs(3),
		RunE: func(_ *cobra.Command, args []string) error {
			return withRBAC(func(ctx context.Context, r *db.RBACRepository) error {
				if err := r.UnbindSender(ctx, args[0], args[1], args[2], cliActor()); err != nil {
					return err
				}
				fmt.Printf("Unbound %s:%s from user %s.\n", args[1], args[2], args[0])
				return nil
			})
		},
	}
}

func newRoleCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "role <id> <operator|peer|external>",
		Short: "Assign a role (sets the authority its bindings resolve to)",
		Args:  cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			if !validRole(args[1]) {
				return fmt.Errorf("invalid role %q: must be one of operator, peer, external", args[1])
			}
			return withRBAC(func(ctx context.Context, r *db.RBACRepository) error {
				if err := r.SetRole(ctx, args[0], args[1], cliActor()); err != nil {
					return err
				}
				fmt.Printf("Set user %s role to %q (authority: %v).\n", args[0], args[1], core.RoleToAuthority(args[1]))
				return nil
			})
		},
	}
}

func newPresetsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "presets",
		Short: "List packaged role presets (turnkey roles with an authority + starting tool policy)",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			_, _ = fmt.Fprintln(w, "PRESET\tAUTHORITY\tTOOL POLICY\tDESCRIPTION")
			for _, p := range core.RolePresets() {
				_, _ = fmt.Fprintf(w, "%s\t%v\t%s %v\t%s\n", p.Name, p.Authority, p.PolicyMode, p.PolicyTools, p.Description)
			}
			return w.Flush()
		},
	}
}

func newGrantPresetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "grant-preset <channel> <sender_id> <preset>",
		Short: "Bind a channel identity to a packaged role preset (e.g. assistant, read-only)",
		Long: "Atomically binds the (channel, sender_id) identity to a user, assigns the preset\n" +
			"as its role (with the preset's code-defined authority), and installs the preset's\n" +
			"starting tool policy for that role, unless the role's policy was already customized\n" +
			"(then it is left as-is). See available presets: roboticus user presets.",
		Args: cobra.ExactArgs(3),
		RunE: func(_ *cobra.Command, args []string) error {
			channel, senderID, presetName := args[0], args[1], args[2]
			preset, ok := core.RolePresetByName(presetName)
			if !ok {
				return fmt.Errorf("unknown preset %q; see: roboticus user presets", presetName)
			}
			return withRBAC(func(ctx context.Context, r *db.RBACRepository) error {
				if err := r.GrantRoleAtomic(ctx, channel, senderID, preset.Name, cliActor()); err != nil {
					return err
				}
				// Seed the preset's starting tool policy for its role — but never clobber
				// an operator's existing customization (shared with the /grant handler and
				// the dashboard RBAC surface via InstallPresetPolicy).
				outcome, err := r.InstallPresetPolicy(ctx, preset.Name, cliActor())
				if err != nil {
					return err
				}
				fmt.Printf("Bound %s:%s to preset %q (authority %v).\n", channel, senderID, preset.Name, preset.Authority)
				if outcome == db.PresetPolicyKeptExisting {
					fmt.Printf("  (kept the existing %s tool policy)\n", preset.Name)
				}
				return nil
			})
		},
	}
}

func newRolePolicyCmd() *cobra.Command {
	var deny, allow []string
	var shouldClear bool
	cmd := &cobra.Command{
		Use:   "role-policy <role>",
		Short: "View or set a role's tool policy (restrict which tools the role may call)",
		Long: "Restrict which tools the agent may call on behalf of a bound user of the given role.\n" +
			"Layered on top of authority gating and purely restrictive: a policy can only forbid\n" +
			"tools, never grant one the role's authority would deny.\n\n" +
			"  --deny t1,t2    forbid these tools (allow all others)\n" +
			"  --allow t1,t2   allow ONLY these tools (forbid all others)\n" +
			"  --clear         remove the policy (authority gating only)\n\n" +
			"With no flags, prints the current policy.",
		Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			role := args[0]
			if !validRole(role) {
				return fmt.Errorf("invalid role %q: must be one of operator, peer, external", role)
			}
			if len(deny) > 0 && len(allow) > 0 {
				return fmt.Errorf("--deny and --allow are mutually exclusive")
			}
			return withRBAC(func(ctx context.Context, r *db.RBACRepository) error {
				switch {
				case shouldClear:
					if err := r.ClearRoleToolPolicy(ctx, role, cliActor()); err != nil {
						return err
					}
					fmt.Printf("Cleared tool policy for role %q (authority gating only).\n", role)
					return nil
				case len(deny) > 0:
					if err := r.SetRoleToolPolicy(ctx, role, core.RoleToolPolicyDeny, deny, cliActor()); err != nil {
						return err
					}
					fmt.Printf("Role %q now denies tools: %v\n", role, deny)
					return nil
				case len(allow) > 0:
					if err := r.SetRoleToolPolicy(ctx, role, core.RoleToolPolicyAllow, allow, cliActor()); err != nil {
						return err
					}
					fmt.Printf("Role %q now allows ONLY tools: %v\n", role, allow)
					return nil
				default:
					pol, err := r.GetRoleToolPolicy(ctx, role)
					if err != nil {
						return err
					}
					if pol == nil {
						fmt.Printf("Role %q has no tool policy (authority gating only).\n", role)
						return nil
					}
					fmt.Printf("Role %q tool policy: mode=%s tools=%v\n", role, pol.Mode, pol.Tools)
					return nil
				}
			})
		},
	}
	cmd.Flags().StringSliceVar(&deny, "deny", nil, "comma-separated tools this role may NOT call")
	cmd.Flags().StringSliceVar(&allow, "allow", nil, "comma-separated tools this role may call (only these)")
	cmd.Flags().BoolVar(&shouldClear, "clear", false, "remove the role's tool policy")
	return cmd
}

func newRemoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "remove <id>",
		Short: "Remove a user and its bindings",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return withRBAC(func(ctx context.Context, r *db.RBACRepository) error {
				if err := r.RemoveUser(ctx, args[0], cliActor()); err != nil {
					return err
				}
				fmt.Printf("Removed user %s.\n", args[0])
				return nil
			})
		},
	}
}
