package tools

import (
	"context"
	"encoding/json"
	"sync"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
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

// SpendDeclarer marks a tool that moves money. The policy financial rule reads
// the amount through SpendCents and caps it. SpendCents must return an error
// when it cannot read a definite amount from params; the rule then denies the
// call. Tools that do not implement SpendDeclarer are not financial.
type SpendDeclarer interface {
	Tool
	SpendCents(params string) (int64, error)
}

// RiskLevel classifies how dangerous a tool invocation is.
type RiskLevel int

const (
	RiskSafe      RiskLevel = iota // No side effects
	RiskCaution                    // Reads data, may expose information
	RiskDangerous                  // Writes data, executes code
	RiskForbidden                  // Operator authority only; never denied to the operator (KOP-433)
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
	FileBackups            *TurnFileBackupLedger
	Store                  db.Querier         // database access (narrow port, not the concrete *db.Store); may be nil in tests
	FS                     FileSystem         // file operations; nil defaults to OSFileSystem
	Runner                 core.ProcessRunner // subprocess execution; nil defaults to OSProcessRunner
	Browser                BrowserActuator    // native web-actuation (managed browser); nil disables the browser_* tools
	Identity               IdentityResolver   // resolve-only, identity.*-scoped keystore view for form-fill reference injection; nil disables identity_ref
	// BrowserActuation is the effective browser posture for this turn: "autonomous" when clicks and
	// keystrokes really execute, or "shadow (plan-only)" when they are staged to a receipt and
	// discarded. Empty when no browser is configured.
	//
	// It is model-VISIBLE state, not decoration. Without it the agent could only discover a plan-only
	// browser by attempting a click and reading the failure, so it would plan and navigate toward an
	// action it was never able to take and burn the turn finding out (KOP-154 (#391)). An operator working
	// around that ends up asserting the posture in the prompt by hand, which is wrong the moment the
	// config changes.
	BrowserActuation string

	// BashUnconfined is the operator's opt-out from bash confinement (sandbox.confine_bash = false).
	// The zero value confines: every bash command can write only beneath Workspace, AllowedPaths and
	// BashExtraWritableRoots, with a private TMPDIR, and bash refuses to run when it cannot confine.
	// On 2026-09-30 a model-written rm run through bash deleted the agent's whole instance home,
	// because only the cwd argument was checked, never the command text.
	BashUnconfined bool
	// BashExtraWritableRoots are sandbox.allowed_paths: roots bash may write that file tools may not.
	BashExtraWritableRoots []string
	// BashEnvPassthrough is sandbox.env_passthrough: names a bash child keeps beyond the env allowlist.
	BashEnvPassthrough []string
	// ProtectedPaths are the keystore and database paths a confined bash command cannot read.
	ProtectedPaths []string

	// ReceiptRetentionMaxCount bounds actuation-receipt retention (0 = DefaultReceiptRetentionMaxCount,
	// negative = keep all). Sourced from BrowserConfig so the audit-evidence window is operator-configured.
	ReceiptRetentionMaxCount int
	// ListDirectoryMaxEntries bounds list_directory entries (0 = DefaultListDirectoryMaxEntries, <0 = unlimited).
	ListDirectoryMaxEntries int
	// ReadFileMaxBytes bounds unpaginated read_file bytes (0 = DefaultReadFileMaxBytes, <0 = unlimited).
	ReadFileMaxBytes int
	// RecalledToolCallIDs tracks tool_call_ids already returned by recall_memory in this turn
	// so repeat identical lookups return a 1-line pointer instead of duplicating 4-6 KB.
	RecalledToolCallIDs *sync.Map

	// ConsentConfirmed reports whether an interactive per-call human confirmation actually cleared
	// THIS tool call - i.e. an ENABLED approval gate approved it. It is false when approvals are
	// disabled (the framework warn-and-proceeds, so no human confirmed the specific call). A
	// consent-gated tool (camera_capture) reads this to decide the consent it submits: it may claim
	// granted consent only when a human really granted it, so camera.require_consent is a live gate
	// in every configuration rather than dead code the tool always satisfies by hardcoding granted.
	ConsentConfirmed bool
	// UntrustedSource names the tool whose outside-author text entered this turn, or "" when none
	// did (KOP-311). The scratchpad tool tags an entry with it, so distillation holds what the
	// entry may have copied from that text for review.
	UntrustedSource string

	// Authority is the turn's resolved authority (the session's security claim, after any
	// injection-caution downgrade). A tool that persists work to run LATER, such as the cron
	// tool, records it so the deferred run cannot exceed the authority of the turn that wrote
	// it. The zero value is core.AuthorityExternal, so a caller that never sets it fails safe.
	Authority core.AuthorityLevel

	// MemoryBudgets holds configured budget percentages per tier (e.g., "working_memory" -> 30).
	MemoryBudgets map[string]float64

	// RequestTools hydrates catalog tools into the live per-turn surface. Set by
	// the ReAct loop (closes over session + registry + embedder). Returns the
	// names actually loaded and any unknown names. Nil when hydration is not
	// wired (tests, non-loop callers) — request_tools degrades gracefully.
	RequestTools func(names []string) (loaded []string, unknown []string)

	// ListTools returns the discoverable tool catalog (name + one-line description).
	// With a query, the embedder ranks the catalog by meaning and ranked is true;
	// when the embedder abstains (or the query is empty) it returns the full catalog
	// and ranked is false. Set by the ReAct loop (closes over the registry). Nil when not wired (tests, non-loop callers) — get_tool_list degrades
	// gracefully. This is the ACTIVE counterpart to the passively-injected catalog:
	// the injected catalog is token-capped and compacts out the long tail on a large
	// tool set, so this lets the model see a tool that was dropped from the passive
	// view before it request_tools it by name.
	ListTools func(query string) (entries []ToolCatalogEntry, ranked bool)

	// SearchCapabilities ranks every registered tool and every skill row against
	// query by meaning, and marks each match with its state on this turn's
	// surface. Set by the ReAct loop (closes over the registry, the embedder and
	// the session's surface). Nil when not wired; search_capabilities then fails
	// loud rather than answering "no match".
	SearchCapabilities func(ctx context.Context, query string, skills []CapabilitySkill) (CapabilitySearchResult, error)

	// FetchAsset downloads a remote binary asset (image/media) to bytes via the
	// SSRF-protected, size-capped channel MediaService, so the agent can actually
	// fulfill "download this image" instead of falsely denying the capability. Set by
	// the daemon (which owns MediaService); nil when not wired — fetch_asset degrades
	// gracefully. The tool writes the returned bytes to the per-turn artifact dir.
	FetchAsset func(ctx context.Context, url string, maxBytes int64) (*FetchedAsset, error)

	// SubagentRunner executes roster subagents in isolated child loops (KOP-314).
	// Nil when not wired (e.g. unit tests without an executor or inside a child loop).
	SubagentRunner SubagentRunner

	// DelegationDepth tracks nesting depth (0 = root/parent turn, 1 = child subagent).
	// Child loops cap at 1 and cannot spawn further subagents.
	DelegationDepth int

	// ToolCallID identifies the current tool invocation so child sessions link back
	// to the exact parent tool call that spawned them.
	ToolCallID string
}

// FetchedAsset is the result of a FetchAsset download: raw bytes plus the server's
// content-type, a suggested filename, and the byte size. A tools-package type so this
// package never imports the channel layer that produces it.
type FetchedAsset struct {
	Data        []byte
	ContentType string
	Filename    string
	SizeBytes   int64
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

	// ContentParts carries multimodal results a tool produces for the model to perceive
	// directly, such as a camera_capture frame. When non-empty, the ReAct loop attaches
	// them to the tool-result message so they enter the model's context as canonical
	// llm.ContentPart values, the same representation a user-sent image carries. Text-only
	// tools leave this nil and are unaffected.
	ContentParts []llm.ContentPart

	// OutsideAuthor says that this output carries text an outside author wrote, although the
	// tool itself is not one that taints (TaintsTurn). A scratchpad read of an entry written in a
	// tainted turn sets it, so the text does not return in a later turn without the mark (KOP-311).
	OutsideAuthor bool

	// Outcome is the tool's OWN report of what happened, for machinery that must not guess.
	//
	// Without it, the only structured channel is the (Result, error) pair -- and that pair is
	// MUTUALLY EXCLUSIVE with useful feedback: the dispatcher's error branch replaces the tool's
	// Output with "error: <err>", while its nil-error branch records status "success" no matter what
	// the Output says. A tool therefore had to choose between reporting failure structurally and
	// handing the model the context it needs to recover. Browser actuation chose recovery, so a
	// failed document upload was recorded as:
	//
	//	browser_set_file_input | status=success | "Browser action failed: cdp: Node is not a file input element"
	//
	// Everything downstream then had to infer failure by string-matching that prose (three sites do
	// today), the truthfulness guards could only check whether a tool RAN rather than whether it
	// SUCCEEDED, and a model asserting "Submit Success: Yes" contradicted no fact the framework held
	// -- because we destroyed the fact at this boundary. The browser layer knew: ActionResult.Success.
	//
	// Zero value is OutcomeUnknown, never OutcomeSuccess: an unmigrated tool must not be able to
	// claim success by staying silent.
	Outcome Outcome
}

// Outcome is a tool's structured report of its own result.
//
// An enum rather than a bool because prose is load-bearing here: "attached 2 of 3 files" is neither
// success nor failure, and forcing it into a bool would recreate the same lossy choice the error
// channel already forces.
type Outcome int

const (
	// OutcomeUnknown is the zero value: the tool did not report an outcome. Callers MUST fall back
	// to their existing inference for these, and must never read silence as success.
	OutcomeUnknown Outcome = iota
	// OutcomeSuccess: the tool did what was asked.
	OutcomeSuccess
	// OutcomeFailed: the tool ran and did NOT do what was asked. Distinct from a Go error, which
	// means the tool could not run at all; a failed actuation is a normal, reportable result.
	OutcomeFailed
	// OutcomePartial: some of the requested work succeeded. Carries a claim of neither.
	OutcomePartial
	// OutcomeUnconfirmed: the action was DELIVERED to the browser but its result was not observed
	// before the turn ended (a mid-flight cancellation/timeout). It MAY have taken effect. Distinct
	// from OutcomeFailed on purpose: labelling a possibly-landed submit "failed" pulls a weak model
	// to re-click (double-submit) and misrecords the state for an RCA. The honest answer is "unknown".
	OutcomeUnconfirmed
)

// String renders the outcome for the recorded trail (tool_calls.status).
func (o Outcome) String() string {
	switch o {
	case OutcomeSuccess:
		return "success"
	case OutcomeFailed:
		return "failed"
	case OutcomePartial:
		return "partial"
	case OutcomeUnconfirmed:
		return "unconfirmed"
	default:
		return "unknown"
	}
}

// ParallelSafeDeclarer marks a tool whose calls may run at the same time as other calls from the
// same model response. It is an explicit opt-in: a read-only risk level is not proof of
// independence (a tool may share a cursor, a browser page or a rate limit). Tools that do not
// implement it always run alone, in the order the model wrote.
type ParallelSafeDeclarer interface {
	ParallelSafe() bool
}

// IsParallelSafe reports whether tool opted in to parallel execution.
func IsParallelSafe(tool Tool) bool {
	d, ok := tool.(ParallelSafeDeclarer)
	return ok && d.ParallelSafe()
}

// SupersessionCompactor marks a tool whose newer successful result can supersede
// an older result of the same tool in the conversation history (KOP-178).
//
// SupersessionKey derives the scope key from the tool call's JSON arguments:
//   - ("*", true) means global supersession (one shared live state such as the
//     managed browser page).
//   - (key, true) means key-scoped supersession (such as a normalized path for
//     list_directory or read_file).
//   - ("", false) means this call never supersedes older results.
//
// CompactSuperseded returns the compacted replacement body for an older tool
// result, respecting the loop's keepText policy for large context windows.
// Returning ("", false) leaves the message untouched (and guarantees idempotency).
type SupersessionCompactor interface {
	SupersessionKey(argsJSON string) (key string, ok bool)
	CompactSuperseded(content string, metadata json.RawMessage, keepText bool) (compacted string, ok bool)
}
