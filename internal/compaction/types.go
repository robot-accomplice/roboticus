// Package compaction is the CORE of the intelligent compaction engine: a pure,
// unit-testable component that sifts WHEAT (load-bearing content) from CHAFF
// (filler) and emits a digest PLUS a fact-preservation proof.
//
// It exists to replace the OLD heuristic ladder (internal/pipeline/compaction.go
// and the agent-layer history-trim ladder), which had two recorded failures:
//   - it dropped a load-bearing count ("160 markdown files") under a tight
//     budget while the surrounding prose survived, so the model later
//     confabulated a plausible-but-wrong number; and
//   - it over-corrected by keeping WHOLE tool messages, recovering the fact at
//     the cost of any real reduction.
//
// The design here makes the guarantee STRUCTURAL and MODEL-INDEPENDENT: the
// deterministic spine identifies wheat using the single-source floor in
// internal/llm (IsLoadBearingToken / ContainsQuantitativeFact) and preserves it
// VERBATIM. An optional cheap-model "chaff pass" only ever sees and rewrites
// CHAFF, so a bad or hostile model output can never drop a load-bearing fact.
// As a backstop, a fact-preservation PROOF asserts every source load-bearing
// token appears in the digest and self-repairs (appends the missing source span
// verbatim) if any is absent — so the returned digest ALWAYS satisfies the
// proof, regardless of what the chaff summarizer did.
//
// This package is pure: no DB, no daemon, no global state. Live wiring
// (runner / storage / consumption) is a deliberately separate follow-up.
package compaction

import "roboticus/internal/llm"

// KeepRecentMessages is the boundary, shared between the digest RUNNER (which
// compacts only the OLDER window, leaving this many recent messages out) and the
// live consumption SEAM (which preserves exactly this many recent messages
// verbatim when it consumes a digest). Keeping it here, in the engine's own
// package, makes the producer/consumer contract a single source of truth so the
// two sides can never drift.
const KeepRecentMessages = 4

// Digest is the compact, fact-preserving representation of a source window plus
// the evidence that the load-bearing guarantee held.
type Digest struct {
	// Messages is the compact representation, preserving role structure.
	Messages []llm.Message
	// Proof records the load-bearing tokens found, whether all were preserved,
	// and any self-repairs performed (Rule-14 recorded state).
	Proof Proof
	// SourceTokens / DigestTokens quantify the reduction (estimated tokens).
	SourceTokens int
	DigestTokens int
	// Model records the summary model used for this digest ("none" when model-free).
	Model string
}

// Proof is the recorded result of the fact-preservation invariant. After a
// successful Compact, AllPreserved is always true (the engine self-repairs until
// it holds); Missing therefore reflects what was missing BEFORE repair, and
// Repairs records the verbatim spans re-appended to satisfy the proof.
type Proof struct {
	// LoadBearing is every distinct load-bearing token in the SOURCE window.
	LoadBearing []string
	// Preserved is the subset of LoadBearing present in the digest after
	// assembly (before any self-repair). Post-repair this equals LoadBearing.
	Preserved []string
	// Missing is the load-bearing tokens absent after assembly, before repair.
	// Empty after a successful Compact.
	Missing []string
	// AllPreserved is the invariant: true on every returned Digest.
	AllPreserved bool
	// Repairs is the verbatim source spans re-appended to restore any token in
	// Missing. One entry per repaired span; empty when no repair was needed.
	Repairs []string
}
