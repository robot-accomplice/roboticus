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
	"WriteScratchpad",           // task scratchpad rows (durable, model-readable, archived)
	"ParkScratchpad",            // ...and the transactional dedup+cap+write form, with its OWN caller
	"AddToolResult",             // tool output into the live model context (thin wrapper)
	"AddToolResultWithStatus",   // ...the typed-status form, which the enforcement path uses directly
	"AddToolResultWithMetadata", // ...and the metadata-carrying form, which has its OWN caller
	"storeSemanticMemory",       // permanent semantic facts
	"storeProceduralMemory",     // permanent distilled procedures (model-readable, same as above)
	"ParkToolOverflow",          // oversized tool output moved out of context but kept retrievable
}

// ContentBoundaries classifies every caller of a ContentSink.
//
// The gate fails on any caller absent from this map. Being honestly recorded as a GAP passes; being
// silently absent does not -- an unclassified crossing looks exactly like a safe one, which is the
// property that let three redaction gaps ship.
var ContentBoundaries = []BoundarySite{
	{
		Sink: "WriteScratchpad", Caller: "ScratchpadTool.Execute",
		Class:  BoundaryRedacted,
		Reason: "WriteScratchpad scrubs credentials at the sink (redact.Credentials), so the model-callable write tool cannot park a key on a durable, distillable pad. Closed KOP-98 (#332).",
	},
	{
		Sink: "ParkScratchpad", Caller: "scratchpadOverflowParker.ParkToolOverflow",
		Class:  BoundaryRedacted,
		Reason: "calls agenttools.RedactSecrets on the overflow before writing -- identity included, because parked overflow is untrusted-REMOTE content and the sink cannot know that -- and ParkScratchpad scrubs credentials again at the sink; the double pass is idempotent",
	},

	{
		Sink: "AddToolResultWithStatus", Caller: "Loop.addToolResultAndRecord",
		Class:  BoundaryRedacted,
		Reason: "the private addToolResult scrubs credentials at the sink, which is where every tool result -- browser, http_fetch, file, mail, MCP bridge -- passes through on its way into context. Closed KOP-103 (#337). This caller moved from AddToolResult to the typed-status form when the executor's recorded status started travelling with the result; the scrub is unchanged because both forms funnel through the same private sink.",
	},
	{
		Sink: "AddToolResultWithMetadata", Caller: "Session.AddToolResult",
		Class:  BoundaryFrameworkAuthored,
		Reason: "the thin wrapper hands its argument straight to the metadata form, which performs the scrub; there is no second crossing here",
	},
	{
		Sink: "AddToolResultWithMetadata", Caller: "Loop.recordToolSuccess",
		Class:  BoundaryRedacted,
		Reason: "Session.AddToolResultWithMetadata scrubs credentials at the sink. This caller is the reason the sink list names BOTH forms: it reaches context without ever touching AddToolResult, so a registry that watched only the wrapper would have declared this path covered while it was not.",
	},
	{
		Sink: "storeSemanticMemory", Caller: "Manager.routeFinding",
		Class:  BoundaryRedacted,
		Reason: "storeSemanticMemory scrubs credentials at the sink; the pad body it distills is additionally scrubbed at the WriteScratchpad sink upstream",
	},
	{
		Sink: "storeProceduralMemory", Caller: "Manager.routeFinding",
		Class:  BoundaryRedacted,
		Reason: "storeProceduralMemory scrubs credentials at the sink for BOTH name and steps. Before it existed the lesson branch wrote model-derived content into procedural_memory via a bare ExecContext, unredacted, while the sibling fact branch was covered only because it happened to route through storeSemanticMemory -- and this gate could not tell the difference, because a raw INSERT is not a named sink. Closed KOP-124 (#358).",
	},
	{
		Sink: "storeProceduralMemory", Caller: "Manager.ApproveReviewCandidate",
		Class:  BoundaryRedacted,
		Reason: "storeProceduralMemory scrubs credentials at the sink. The held candidate was also scrubbed when holdCandidate queued it (KOP-311), so the review queue never holds a value the sink would remove.",
	},
	{
		Sink: "storeSemanticMemory", Caller: "Manager.IngestTurn",
		Class:  BoundaryRedacted,
		Reason: "storeSemanticMemory scrubs credentials at the sink, so session content carrying a page-derived token no longer lands in permanent, cross-session memory. Closed KOP-119 (#353).",
	},
	{
		Sink: "storeSemanticMemory", Caller: "Manager.PromoteSessionSummary",
		Class:  BoundaryRedacted,
		Reason: "storeSemanticMemory scrubs credentials at the sink; the summary inherits the same protection as every other write to the table. Closed KOP-119 (#353).",
	},
	{
		Sink: "ParkToolOverflow", Caller: "Loop.boundToolResultForContext",
		Class:  BoundaryUpstream,
		Reason: "the parker itself redacts (scratchpadOverflowParker.ParkToolOverflow, classified BoundaryRedacted above)",
	},
}

// KnownBoundaryGaps is the RATCHET, and it is now ZERO: no externally-derived content crosses into
// durable storage or model context unredacted.
//
// The number tells the short history of this file. It was seeded at 2 -- the gaps a six-auditor
// comprehensive audit found. The gate's first run raised it to 4 by enumerating two the audit had
// missed. Fixing all four at the SINKS rather than at the call sites took it to 0, and closing them
// that way surfaced a fifth path (Loop.recordToolSuccess reaching context without ever calling
// AddToolResult) that no amount of care at a call site would have revealed.
//
// It may not go up: a new unredacted crossing must force a deliberate edit here and a conversation,
// not slide through as one more line in a diff.
const KnownBoundaryGaps = 0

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
