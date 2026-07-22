// boundary_registry.go enumerates every place externally-derived content crosses into durable
// storage or the model's context, and requires each to declare whether it is redacted.
//
// WHY THIS EXISTS, stated plainly because the reason is the whole design:
//
// Redaction in this codebase has been added three separate times, each at the call site whoever was
// looking at happened to be holding, and each time the sibling sites were missed:
//
//   - tool INPUT is redacted at persistence (loop_progress.go), tool OUTPUT is not
//   - the PARKED overflow tail is redacted (tool_overflow_parker.go), the KEPT head is not
//   - the automatic parking path is redacted, the model-callable scratchpad WRITE tool is not
//
// The commit that added the second of those states the correct principle in its own comment --
// "covers every tool at the single choke point rather than per-tool" -- and then applies it to one
// of the two paths. So this is not an knowledge problem, and it is not a diligence problem that more
// care would fix: at the moment of the edit, a local fix genuinely looks complete, because the class
// is not visible from the site. Written rules cannot make it visible. An enumeration can.
//
// This registry is the same shape as retention_registry.go, which has already caught two real
// defects by the same mechanism: enumerate reality, require every entry classified, ratchet the
// known gaps so they can only shrink. The difference is what is enumerated -- there, timestamped
// tables; here, the call sites that let content cross a boundary.
package redact

// BoundaryClass says how a call site handles externally-derived content.
type BoundaryClass int

const (
	// BoundaryRedacted: the site routes content through RedactSecrets/RedactToolInput before the
	// content crosses. This is the only class that actually protects anything.
	BoundaryRedacted BoundaryClass = iota
	// BoundaryUpstream: the content was already redacted at a NAMED upstream site and cannot have
	// acquired new secrets since. The upstream site must be named in the reason, because an
	// unnamed "handled elsewhere" is how a gap hides: the claim becomes unfalsifiable.
	BoundaryUpstream
	// BoundaryFrameworkAuthored: the content originates in the framework -- prompt scaffolding, a
	// rendered summary of typed evidence, an error string we wrote -- not from a tool, a page, or
	// the model. There is nothing external to redact.
	BoundaryFrameworkAuthored
	// BoundaryGap: externally-derived content crosses UNREDACTED. A recorded gap is a known defect
	// with an issue behind it, not an exemption. The ratchet test forbids this set from growing.
	BoundaryGap
)

// BoundarySite is one call site where content crosses. `Sink` names the function that performs the
// crossing; `Caller` names the function that hands it the content. The pair is what matters: a sink
// is safe or unsafe only relative to who feeds it.
type BoundarySite struct {
	Sink   string
	Caller string
	Class  BoundaryClass
	// Reason must name the upstream redactor (BoundaryUpstream), why the content is framework
	// authored (BoundaryFrameworkAuthored), or WHAT can leak and the issue tracking it
	// (BoundaryGap). A reason that does not do its job is caught by the gate.
	Reason string
}

// ContentSinks are the functions through which externally-derived content becomes durable or enters
// the model's context. The enumeration gate walks the AST for callers of these and requires every
// caller to appear in ContentBoundaries.
//
// Adding a new sink here is how a new persistence or injection path gets covered. Forgetting to add
// one is the residual hole in this gate, which is why the list is deliberately small and named after
// the narrow choke points rather than after broad helpers.
var ContentSinks = []string{
	"WriteScratchpad",     // task scratchpad rows (durable, model-readable, archived)
	"AddToolResult",       // tool output into the live model context
	"storeSemanticMemory", // permanent semantic facts
	"ParkToolOverflow",    // oversized tool output moved out of context but kept retrievable
}

// ContentBoundaries classifies every caller of a ContentSink.
//
// The gate fails on any caller absent from this map. Being honestly recorded as a GAP passes; being
// silently absent does not -- an unclassified crossing looks exactly like a safe one, which is the
// property that let three redaction gaps ship.
var ContentBoundaries = []BoundarySite{
	{
		Sink: "WriteScratchpad", Caller: "ScratchpadTool.Execute",
		Class:  BoundaryGap,
		Reason: "model-supplied content is persisted verbatim to working_memory, read back into future turns, and can be promoted into permanent semantic_memory by distillation. A secret the agent read from a page and parked is durable and cross-session. Tracked in #332.",
	},
	{
		Sink: "WriteScratchpad", Caller: "scratchpadOverflowParker.ParkToolOverflow",
		Class:  BoundaryRedacted,
		Reason: "calls agenttools.RedactSecrets on the overflow before writing, and logs which credential kinds were found",
	},
	{
		Sink: "AddToolResult", Caller: "Loop.addToolResultAndRecord",
		Class:  BoundaryGap,
		Reason: "the KEPT head of every tool result enters model context unredacted for non-browser tools; only tool INPUT is scrubbed at persistence and only the discarded overflow tail is scrubbed at parking. http_fetch, file, mail and MCP-bridge output are affected. Tracked in #337.",
	},
	{
		Sink: "storeSemanticMemory", Caller: "Manager.routeFinding",
		Class:  BoundaryUpstream,
		Reason: "content originates in a scratchpad pad body; redaction is owed at the pad WRITE boundary (see the ScratchpadTool.Execute gap, #332) rather than re-applied here, so there is exactly one place to fix",
	},
	{
		Sink: "storeSemanticMemory", Caller: "Manager.IngestTurn",
		Class:  BoundaryGap,
		Reason: "session message content -- which on a tool-using turn can carry page text or API responses -- is written to PERMANENT semantic_memory unredacted. internal/agent/memory contains no redaction at all. Worse than the scratchpad gaps: semantic_memory is surfaced into future sessions' memory index indefinitely. Found by this gate on its first run, missed by the audit. Tracked in #353.",
	},
	{
		Sink: "storeSemanticMemory", Caller: "Manager.PromoteSessionSummary",
		Class:  BoundaryGap,
		Reason: "the session summary is assembled from session content and written to permanent semantic_memory unredacted, with the same cross-session exposure as the IngestTurn crossing. Tracked in #353.",
	},
	{
		Sink: "ParkToolOverflow", Caller: "Loop.boundToolResultForContext",
		Class:  BoundaryUpstream,
		Reason: "the parker itself redacts (scratchpadOverflowParker.ParkToolOverflow, classified BoundaryRedacted above)",
	},
}

// KnownBoundaryGaps is the RATCHET. Four crossings are known-unredacted today, each with an issue.
// It started at 2 -- what the audit found -- and the gate immediately raised it to 4 by enumerating
// two more nobody had looked at. That correction is the mechanism working, not a failure of it.
// The number may go DOWN as they are fixed. It may not go up: a new unredacted crossing must force
// a deliberate edit here and a conversation, not slide through as one more line in a diff.
//
// Lowering it is the work. Raising it is a decision someone has to defend.
const KnownBoundaryGaps = 4

// BoundaryGaps returns the recorded gaps, so the set is reportable rather than buried in source.
func BoundaryGaps() []BoundarySite {
	var out []BoundarySite
	for _, s := range ContentBoundaries {
		if s.Class == BoundaryGap {
			out = append(out, s)
		}
	}
	return out
}
