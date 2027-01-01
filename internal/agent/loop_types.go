// Code organization: part of package agent, split from loop.go (~500-line cap).
package agent

import (
	"errors"
	"fmt"
	"time"

	"roboticus/internal/core"
)

// ErrMaxTurns is returned when the ReAct loop exceeds the configured turn limit.
var ErrMaxTurns = errors.New("max turns exceeded")

// LoopState represents the current phase of the ReAct state machine.
type LoopState int

const (
	StateThinking   LoopState = iota // LLM is generating a response
	StateActing                      // Executing a tool call
	StateObserving                   // Processing tool results
	StatePersisting                  // Saving state (memory, context)
	StateReflecting                  // Interpreting observed results without reopening tools
	StateIdle                        // No progress detected
	StateDone                        // Terminal state
	StateSuspended                   // Terminal for THIS run: turn yielded awaiting async approval; a reconciler resumes it
)

func (s LoopState) String() string {
	switch s {
	case StateThinking:
		return "thinking"
	case StateActing:
		return "acting"
	case StateObserving:
		return "observing"
	case StatePersisting:
		return "persisting"
	case StateReflecting:
		return "reflecting"
	case StateIdle:
		return "idle"
	case StateDone:
		return "done"
	case StateSuspended:
		return "suspended"
	default:
		return fmt.Sprintf("unknown(%d)", int(s))
	}
}

// Action represents what the agent decided to do in this iteration.
type Action int

const (
	ActionThink   Action = iota // Continue reasoning
	ActionAct                   // Invoke a tool
	ActionObserve               // Process observation
	ActionPersist               // Save state
	ActionReflect               // Interpret observed results without tools
	ActionNoOp                  // Nothing useful happened
	ActionFinish                // Terminate loop
)

// LoopConfig controls the ReAct loop behavior.
type LoopConfig struct {
	MaxTurns int // Maximum thinking iterations before forced stop
	// ToolResultContextTokens bounds what one tool result may inject into context (0 = auto,
	// negative disables). agent.tool_result_context_tokens.
	ToolResultContextTokens int
	// ParallelToolWorkers bounds concurrent parallel-safe tool calls per response (0 = auto,
	// negative disables). agent.parallel_tool_workers.
	ParallelToolWorkers    int
	IdleThreshold          int           // Consecutive NoOps before entering Idle state
	LoopWindow             int           // Sliding window size for loop detection
	MaxSameRouteNoProgress int           // Same-route repeated no-progress completions before termination
	MaxReadOnlyExploration int           // Successful read-only exploration steps on execute_directly turns before termination
	ReadOnlyHardCap        int           // Total read-only tool calls per turn before hard suppression (0 = auto 3*MaxReadOnlyExploration, <0 = disabled)
	MaxLoopDuration        time.Duration // Wall-clock deadline for entire ReAct loop
	// ThreatCautionCeiling is the authority a turn is capped at once injection is detected. The
	// pipeline applies it to hostile INBOUND text; the loop applies the same ceiling when hostile
	// text arrives mid-turn in TOOL OUTPUT, so a page the agent reads cannot be safer than the
	// same content pasted into the request. Zero value (External) is the fail-closed default.
	ThreatCautionCeiling core.AuthorityLevel
	// ReceiptRetentionMaxCount bounds actuation-receipt retention, passed into each turn's ToolContext
	// (0 = default, negative = keep all). Sourced from BrowserConfig so the audit-evidence window is
	// operator-configured rather than a hardcoded ~4-day default.
	ReceiptRetentionMaxCount int
	ListDirectoryMaxEntries  int
	ReadFileMaxBytes         int
	DefaultAgentID           string
	// BrowserActuation is the effective browser posture, passed into each turn's ToolContext so the
	// agent can see whether actuation really executes before it plans around it.
	BrowserActuation string
	// BashUnconfined and BashExtraWritableRoots are passed into each turn's ToolContext; see
	// tools.Context. The zero value is the confined default.
	BashUnconfined         bool
	BashExtraWritableRoots []string
	// BashEnvPassthrough and ProtectedPaths are sandbox.env_passthrough and Config.ProtectedPaths,
	// passed into each turn's ToolContext (KOP-313).
	BashEnvPassthrough []string
	ProtectedPaths     []string
	// UntrustedTaintOff turns off the turn-taint gate (security.untrusted_taint = false). The
	// zero value keeps the gate on, so a loop built without this field set (a subagent, a test
	// harness) fails closed (KOP-311).
	UntrustedTaintOff bool
	// DisableMemoryIngest prevents Loop.persist from writing turn memories into
	// durable storage when PostTurnIngest is false (e.g. benchmark turns, #325).
	DisableMemoryIngest bool
	// TurnBackupRoot overrides the base directory for per-request file backups
	// (defaults to tools.DefaultTurnBackupRoot() in the roboticus data directory, #359).
	TurnBackupRoot string

	// BoundarySecret is the HMAC key for output trust-boundary verification. It
	// MUST match the key used to tag the system prompt; a nil/empty key makes
	// boundary tags forgeable, defeating injection-boundary detection.
	BoundarySecret []byte
	LongTurn       LongTurnPolicy
	MemoryBudgets  map[string]float64
}

// DefaultLoopConfig returns sensible defaults.
func DefaultLoopConfig() LoopConfig {
	return LoopConfig{
		MaxTurns:               core.DefaultMaxReactTurns, // single source; operator override is agent.autonomy_max_react_turns
		MaxLoopDuration:        300 * time.Second,         // 5 min — local models need 60-80s per call
		IdleThreshold:          3,
		LoopWindow:             3,
		MaxSameRouteNoProgress: 2,
		MaxReadOnlyExploration: core.DefaultMaxReadOnlyExploration,
	}
}
