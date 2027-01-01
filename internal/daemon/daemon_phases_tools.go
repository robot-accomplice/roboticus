// Code organization: part of package daemon, split from daemon_phases.go by responsibility to honor
// the ~500-line cap. daemon_phases.go holds the boot phases that construct daemon subsystems; this
// file holds builtin TOOL REGISTRATION and the name checks derived from it, which the CLI also uses
// without a running daemon.
package daemon

import (
	"fmt"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agent"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/calendarruntime"
	"roboticus/internal/channel"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/keystore"
	"roboticus/internal/security"
)

// registerBuiltinTools registers all builtin agent tools onto the registry
// (matching Rust's tool_registry setup): execution, filesystem, scheduling,
// introspection, memory, channel/subagent, data, and web tools. (Boot phase 5.)
func registerBuiltinTools(tools *agent.ToolRegistry, cfg *core.Config, store *db.Store, ks *keystore.Keystore, router func() *channel.Router) {
	// Register builtin tools (matching Rust's tool_registry setup).
	// Execution tools.
	tools.Register(&agenttools.EchoTool{})
	if security.BashAvailable(cfg.Sandbox.ConfineBash) {
		tools.Register(&agenttools.BashTool{})
	}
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
	introspection := agenttools.NewIntrospectionTool(cfg.Agent.Name, version, tools.Names)
	tools.Register(introspection)
	tools.Register(agenttools.NewIntrospectionAliasTool("introspection", introspection))
	tools.Register(&agenttools.RequestToolsTool{})
	tools.Register(&agenttools.GetToolListTool{})
	tools.Register(&agenttools.SearchCapabilitiesTool{})
	tools.Register(&agenttools.FetchAssetTool{})

	// Agent-invocable mechanic self-repair (user-directed): runs the same shared
	// database-repair routine as `roboticus mechanic --repair`, online-safe on the
	// daemon's own connection.
	tools.Register(agenttools.NewMechanicRepairTool(store, cfg.Mechanic.QuarantineRetentionDays, cfg.Sessions.RetentionDays, &cfg.Memory.Retention))
	tools.Register(agenttools.NewListMechanicAuditTool(store))

	// Local-model concierge (grounded): recommend_local_model reports detected
	// hardware + the catalog so advice about which local model to run is grounded,
	// not guessed; set_local_model switches the bundled chat host to a catalog model
	// (user-directed) via the canonical validated config path.
	tools.Register(agenttools.NewRecommendLocalModelTool())
	tools.Register(agenttools.NewSetLocalModelTool(store))
	tools.Register(agenttools.NewConfigGetTool(cfg, nil))
	tools.Register(agenttools.NewConfigValidateTool(cfg, nil))
	tools.Register(agenttools.NewConfigSetTool(store))
	tools.Register(agenttools.NewListSessionsTool(store))
	tools.Register(agenttools.NewListRecentTurnsTool(store))
	tools.Register(agenttools.NewGetFrictionReportTool(store))
	tools.Register(agenttools.NewGetTurnDiagnosticsTool(store))
	tools.Register(agenttools.NewGetTurnTraceTool(store))
	tools.Register(agenttools.NewGetDaemonStatusTool(version, cfg, nil))
	tools.Register(agenttools.NewGCModelsTool(cfg, nil))

	// Memory tools.
	tools.Register(agenttools.NewMemoryRecallToolWithOptions(store, cfg.Memory.RecallBatchMax, cfg.Memory.RecallMaxOutputBytes))
	tools.Register(agenttools.NewMemoryForgetTool(store))
	tools.Register(agenttools.NewScratchpadTool(store))
	tools.Register(agenttools.NewGraphQueryTool(store))
	tools.Register(agenttools.NewWorkflowSearchTool(store))
	tools.Register(agenttools.NewPolicyIngestTool(store, cfg.Agent.Name))
	tools.Register(agenttools.NewDecideProposalTool(store))
	tools.Register(agenttools.NewDecideRuleProposalTool(store))
	tools.Register(agenttools.NewDecideGrantRequestTool(store))

	// Channel and subagent introspection.
	tools.Register(&agenttools.ChannelHealthTool{})
	// channel_send: the ONE outbound tool for the chat channels, Telegram among them. It
	// registers here, in boot phase 5, and NOT where the router is built in phase 8: phase 7
	// resolves the frozen persona tool surface, and personaGroups ignores a name no registry
	// provides, so a phase-8 registration would drop the tool from the frozen surface without
	// a word. The router accessor resolves per call instead. It is on the approval gate
	// (appendChannelSendGatedTools) and refuses without a confirmed approval.
	if sendableChannelEnabled(cfg) {
		for _, t := range agenttools.NewChannelSendTools(&routerChannelSender{router: router}) {
			tools.Register(t)
		}
	}
	// Mail tools, only when email is configured: one set of services per mail account
	// (registerMailTools, KOP-293 gap 2).
	if cfg.Channels.Email != nil && cfg.Channels.Email.Enabled {
		registerMailTools(tools, cfg.Channels.Email, store, ks, operatorEmails(cfg.Agent.Workspace))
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
	// Slack read and write tools, for the configured mode only (registerSlackTools). Posts and
	// reactions are on the approval gate (appendSlackGatedTools).
	if cfg.Channels.Slack != nil && cfg.Channels.Slack.Enabled {
		registerSlackTools(tools, cfg.Channels.Slack, ks)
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
		tools.Register(&agenttools.BrowserLinkGraphTool{})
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
	// nil router: the throwaway registry runs nothing, and channel_send resolves its router
	// per call, so registration needs no live one. Its PRESENCE still depends on cfg alone,
	// which is why sendableChannelEnabled reads the config and not the builder.
	registerBuiltinTools(reg, cfg, nil, nil, nil)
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
