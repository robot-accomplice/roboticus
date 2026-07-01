package tools

import (
	"context"
	"encoding/json"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

// Tool is the interface every agent tool must implement.
type Tool interface {
	Name() string
	Description() string
	Risk() RiskLevel
	ParameterSchema() json.RawMessage
	Execute(ctx context.Context, params string, tctx *Context) (*Result, error)
}

// ExecutableBackedTool marks an optional model-visible tool that depends on a
// host executable. Registries use this contract to prove availability before
// advertising the tool to the model.
type ExecutableBackedTool interface {
	Tool
	ResolveExecutable() (string, error)
	WithResolvedExecutable(path string) Tool
}

// RiskLevel classifies how dangerous a tool invocation is.
type RiskLevel int

const (
	RiskSafe      RiskLevel = iota // No side effects
	RiskCaution                    // Reads data, may expose information
	RiskDangerous                  // Writes data, executes code
	RiskForbidden                  // Never allowed without explicit creator override
)

func (r RiskLevel) String() string {
	switch r {
	case RiskSafe:
		return "safe"
	case RiskCaution:
		return "caution"
	case RiskDangerous:
		return "dangerous"
	case RiskForbidden:
		return "forbidden"
	default:
		return "unknown"
	}
}

// Context provides runtime information to tool execution.
type Context struct {
	SessionID              string
	AgentID                string
	AgentName              string
	Workspace              string
	PathAnchor             string // optional per-turn anchor for relative read/inspection paths
	DestinationRoot        string // optional per-turn root for artifact authoring destinations
	ExpectedArtifactPaths  []string
	ExpectedSourceURLs     []string
	AllowedPaths           []string
	Channel                string
	RecipientID            string
	ProtectedReadOnlyPaths []string
	Store                  db.Querier         // database access (narrow port, not the concrete *db.Store); may be nil in tests
	FS                     FileSystem         // file operations; nil defaults to OSFileSystem
	Runner                 core.ProcessRunner // subprocess execution; nil defaults to OSProcessRunner

	// MemoryBudgets holds configured budget percentages per tier (e.g., "working" -> 30).
	MemoryBudgets map[string]float64

	// RequestTools hydrates catalog tools into the live per-turn surface. Set by
	// the ReAct loop (closes over session + registry + embedder). Returns the
	// names actually loaded and any unknown names. Nil when hydration is not
	// wired (tests, non-loop callers) — request_tools degrades gracefully.
	RequestTools func(names []string) (loaded []string, unknown []string)

	// ListTools returns the discoverable tool catalog (name + one-line description),
	// optionally filtered by a search query. Set by the ReAct loop (closes over the
	// registry). Nil when not wired (tests, non-loop callers) — get_tool_list degrades
	// gracefully. This is the ACTIVE counterpart to the passively-injected catalog:
	// the injected catalog is token-capped and compacts out the long tail on a large
	// tool set, so this lets the model see a tool that was dropped from the passive
	// view before it request_tools it by name.
	ListTools func(query string) []ToolCatalogEntry
}

// GetFS returns the filesystem, defaulting to real OS operations.
func (c *Context) GetFS() FileSystem {
	if c.FS != nil {
		return c.FS
	}
	return OSFileSystem{}
}

// GetRunner returns the process runner, defaulting to real OS execution.
func (c *Context) GetRunner() core.ProcessRunner {
	if c.Runner != nil {
		return c.Runner
	}
	return core.OSProcessRunner{}
}

// Result holds the output of a tool execution.
type Result struct {
	Output   string
	Metadata json.RawMessage // optional structured data
	Source   string          // "builtin", "plugin", "mcp" — for flight recorder
}
