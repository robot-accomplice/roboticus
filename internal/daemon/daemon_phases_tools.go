// Code organization: part of package daemon, split from daemon_phases.go by responsibility to honor
// the ~500-line cap. daemon_phases.go holds the boot phases that construct daemon subsystems; this
// file holds builtin TOOL REGISTRATION and the name checks derived from it, which the CLI also uses
// without a running daemon.
package daemon

import (
	"fmt"
	"strings"

	"github.com/rs/zerolog/log"

	"kopos/internal/agent"
	agenttools "kopos/internal/agent/tools"
	"kopos/internal/calendarruntime"
	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/internal/mail"
	"kopos/internal/mailruntime"
)

// registerBuiltinTools registers all builtin agent tools onto the registry
// (matching Rust's tool_registry setup): execution, filesystem, scheduling,
// introspection, memory, channel/subagent, data, and web tools. (Boot phase 5.)
func registerBuiltinTools(tools *agent.ToolRegistry, cfg *core.Config, store *db.Store, ks *core.Keystore) {
	// Register builtin tools (matching Rust's tool_registry setup).
	// Execution tools.
	tools.Register(&agenttools.EchoTool{})
	tools.Register(&agenttools.BashTool{})
	tools.Register(agenttools.NewScopedCLITool())

	// Filesystem tools.
	tools.Register(&agenttools.ReadFileTool{})
	tools.Register(&agenttools.WriteFileTool{})
	if cfg.Obsidian.Enabled && strings.TrimSpace(cfg.Obsidian.VaultPath) != "" {
		tools.Register(&agenttools.ObsidianWriteTool{VaultPath: cfg.Obsidian.VaultPath})
	}
	tools.Register(&agenttools.EditFileTool{})
	tools.Register(&agenttools.ListDirectoryTool{})
	tools.Register(&agenttools.SearchFilesTool{})
	tools.Register(&agenttools.GlobFilesTool{})
	tools.Register(&agenttools.ProjectInventoryTool{})

	// Scheduling.
	tools.Register(&agenttools.CronTool{})

	// Introspection tools.
	tools.Register(&agenttools.RuntimeContextTool{})
	tools.Register(&agenttools.MemoryStatsTool{})
	introspection := agenttools.NewIntrospectionTool(cfg.Agent.Name, "0.1.0", tools.Names)
	tools.Register(introspection)
	tools.Register(agenttools.NewIntrospectionAliasTool("introspection", introspection))
	tools.Register(&agenttools.RequestToolsTool{})
	tools.Register(&agenttools.GetToolListTool{})
	tools.Register(&agenttools.FetchAssetTool{})

	// Agent-invocable mechanic self-repair (user-directed): runs the same shared
	// database-repair routine as `kopos mechanic --repair`, online-safe on the
	// daemon's own connection.
	tools.Register(agenttools.NewMechanicRepairTool(store, cfg.Mechanic.QuarantineRetentionDays, cfg.Sessions.RetentionDays, &cfg.Memory.Retention))

	// Local-model concierge (grounded): recommend_local_model reports detected
	// hardware + the catalog so advice about which local model to run is grounded,
	// not guessed; set_local_model switches the bundled chat host to a catalog model
	// (user-directed) via the canonical validated config path.
	tools.Register(agenttools.NewRecommendLocalModelTool())
	tools.Register(agenttools.NewSetLocalModelTool(store))
	tools.Register(agenttools.NewConfigSetTool(store))

	// Memory tools.
	tools.Register(agenttools.NewMemoryRecallToolWithBatchMax(store, cfg.Memory.RecallBatchMax))
	tools.Register(agenttools.NewScratchpadTool(store))
	tools.Register(agenttools.NewGraphQueryTool(store))
	tools.Register(agenttools.NewWorkflowSearchTool(store))
	tools.Register(agenttools.NewPolicyIngestTool(store, cfg.Agent.Name))

	// Channel and subagent introspection.
	tools.Register(&agenttools.ChannelHealthTool{})
	// Read-only inbox summarize — only when IMAP email is configured. Uses the
	// same config resolution as the email channel adapter (ConfigFromCore), and
	// fetches with BODY.PEEK so summarizing never marks the user's mail seen.
	if cfg.Channels.Email != nil && cfg.Channels.Email.Enabled {
		emailCfg, err := mailruntime.ConfigFromCore(cfg.Channels.Email, ks)
		if err == nil && emailCfg.SMTPHost != "" {
			// send_email (KOP-293 gap 7). RiskDangerous, so every send goes through the
			// approval gate. The outbox ledger is the same durable dedup the channel uses;
			// the tool's key prefix keeps the two sets of claims apart.
			sender := mail.NewService(emailCfg)
			if outbox := db.NewMailOutbox(store); outbox != nil {
				sender.SetSendLedger(outbox)
			}
			if threads := db.NewMailMessages(store); threads != nil {
				sender.SetThreadStore(threads)
			}
			tools.Register(&agenttools.SendEmailTool{Sender: sender})
		}
		if err == nil && emailCfg.IMAPHost != "" {
			svc := mail.NewService(emailCfg)
			tools.Register(&agenttools.EmailInboxTool{Reader: svc})
			// Folder tools (KOP-293 gap 5). Reads use EXAMINE and BODY.PEEK; move and
			// archive are RiskDangerous, so they go through the approval gate.
			tools.Register(&agenttools.SearchMailTool{Mailbox: svc})
			tools.Register(&agenttools.ReadMailTool{Mailbox: svc})
			tools.Register(&agenttools.ListMailFoldersTool{Mailbox: svc})
			tools.Register(&agenttools.MoveMailTool{Mailbox: svc})
			tools.Register(&agenttools.ArchiveMailTool{Mailbox: svc})
			// draft_email (KOP-293 gap 6). RiskDangerous: it writes into the operator's
			// mailbox. Its own Service reads the durable thread store, so a draft reply
			// threads like a sent one. A draft is not recorded there: nothing was sent.
			drafter := mail.NewService(emailCfg)
			if threads := db.NewMailMessages(store); threads != nil {
				drafter.SetThreadStore(threads)
			}
			tools.Register(&agenttools.DraftEmailTool{Drafter: drafter})
		}
	}
	// Calendar tools: reads are RiskCaution; writes are RiskDangerous, on the approval gate, and
	// refuse without a confirmed approval (KOP-358). registerCalendar reports a build failure.
	if cfg.Channels.Calendar != nil && cfg.Channels.Calendar.Enabled {
		if rt, err := calendarruntime.FromCore(cfg.Channels.Calendar, ks); err == nil {
			for _, t := range agenttools.NewCalendarTools(rt.Client, rt.Settings) {
				tools.Register(t)
			}
		}
	}
	tools.Register(&agenttools.SubagentStatusTool{})
	tools.Register(&agenttools.SubagentRosterTool{})
	tools.Register(&agenttools.AvailableSkillsTool{})
	tools.Register(agenttools.NewComposeSkillTool(core.SkillsDir(cfg)))
	tools.Register(&agenttools.ComposeSubagentTool{})
	tools.Register(&agenttools.OrchestrateSubagentsTool{})
	tools.Register(&agenttools.TaskStatusTool{})
	tools.Register(&agenttools.ListOpenTasksTool{})
	tools.Register(&agenttools.RetryTaskTool{})

	// Data tools (hippocampus).
	tools.Register(&agenttools.CreateTableTool{})
	tools.Register(&agenttools.QueryTableTool{})
	tools.Register(&agenttools.InsertRowTool{})
	tools.Register(&agenttools.AlterTableTool{})
	tools.Register(&agenttools.DropTableTool{})

	registerWebTools(tools, cfg.WebTools)

	// Native web actuation: expose the managed browser as six first-class tools when
	// the operator opts in. The browser runtime itself is injected per turn via the
	// ToolContext (constructed in phasePipeline); these tool structs are stateless.
	// Gated so a disabled runtime does not advertise tools that can only report
	// "unavailable".
	if cfg.Browser.Enabled {
		tools.Register(&agenttools.BrowserNavigateTool{})
		tools.Register(&agenttools.BrowserReadPageTool{})
		tools.Register(&agenttools.BrowserReadTextTool{})
		tools.Register(&agenttools.BrowserScreenshotTool{})
		tools.Register(&agenttools.BrowserClickTool{})
		tools.Register(&agenttools.BrowserTypeTool{})
		tools.Register(&agenttools.BrowserSetFileInputTool{})
		tools.Register(&agenttools.BrowserEvaluateTool{})
		tools.Register(&agenttools.BrowserTabsTool{})
		tools.Register(&agenttools.BrowserSwitchTabTool{})
		tools.Register(&agenttools.BrowserCloseTabTool{})
	}

	// Camera capture: expose camera_capture only when the operator enables the runtime
	// camera and its provider is available. Gated so a disabled camera advertises no
	// tool, which is what makes "take a photo on user direction only" structural -- there
	// is no other capture path in the request loop.
	registerCameraTool(tools, buildCameraService(cfg.Camera))

	// Key-safety: register the operator's keystore values as scrub-literals so RedactSecrets removes any
	// that leak into (a) browser read/eval OUTPUT a page echoes back, and (b) TOOL-INPUT persisted to a
	// durable sink (state.db tool_calls, approval rows, diagnostics — the D2 redaction chokepoint). This
	// is where the operator's own identity/PII (name/DOB/address stored in the keystore) is scrubbed from
	// form-typed tool input before it persists (ABORT AD-8 / D2-source). Registered REGARDLESS of the
	// browser feature, because tool-input redaction is not browser-specific. Values are read from the
	// unlocked keystore at boot; harmless when nil.
	if ks != nil {
		// Same helper the runtime mutation sites call, so boot and runtime cannot drift.
		agenttools.RefreshRedactionFromKeystore(ks)
	}

	bootStep(5, bootSteps, "Identity resolved")
	bootDetail("name", cfg.Agent.Name)
	bootDetail("id", cfg.Agent.ID)
	bootDetail("tools", fmt.Sprintf("%d registered", len(tools.Names())))
	log.Info().Int("count", len(tools.Names())).Strs("tools", tools.Names()).Msg("[startup 5/12] identity resolved, tools registered")
}

// BuiltinToolNames returns the names registerBuiltinTools registers for cfg. It builds a throwaway
// registry through that same call and reads the names back, so this list and the real boot
// registration cannot drift. It needs no running daemon, which is why the CLI can use it to check
// tool names in an app manifest. nil store and keystore are safe here: tool constructors only keep
// them, and the registry is discarded without running anything.
func BuiltinToolNames(cfg *core.Config) []string {
	reg := agent.NewToolRegistry()
	registerBuiltinTools(reg, cfg, nil, nil)
	return reg.Names()
}

// ToolNameValidatorFromBuiltins returns a validator for tool names in an app manifest when no daemon
// is running (the CLI install path). A name passes when it is a builtin tool for cfg, or when it has
// the prefix of an MCP server that cfg declares.
//
// WHY the MCP exemption: an MCP tool name (mcp__<server>__<tool>) exists only after the server
// connects and lists its tools, which needs a running daemon. Rejecting those names here would
// break a legitimate install. The exemption is bounded to servers cfg names, so an arbitrary unknown
// name is still an error, and with no MCP servers in cfg there is no exemption at all. The
// running-daemon path validates against the live registry instead and has no exemption.
func ToolNameValidatorFromBuiltins(cfg *core.Config) func(string) error {
	builtin := map[string]bool{}
	for _, n := range BuiltinToolNames(cfg) {
		builtin[n] = true
	}
	var mcpPrefixes []string
	for _, srv := range cfg.MCP.Servers {
		if strings.TrimSpace(srv.Name) != "" {
			mcpPrefixes = append(mcpPrefixes, agenttools.MCPToolName(srv.Name, ""))
		}
	}
	return func(name string) error {
		if builtin[name] {
			return nil
		}
		for _, p := range mcpPrefixes {
			if strings.HasPrefix(name, p) && len(name) > len(p) {
				return nil
			}
		}
		return fmt.Errorf("not a builtin tool and not under a configured MCP server")
	}
}
