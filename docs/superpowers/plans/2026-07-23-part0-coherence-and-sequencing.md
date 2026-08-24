# KOP-36 (#268) Realtime Ingestion: Cross-Plan Coherence

This is the systemic view over the six part-plans. It exists so the parts compose into one coherent
feature rather than six adjacent ones, and so no part re-derives what another owns.

Spec: `docs/superpowers/specs/2026-07-23-realtime-conversation-ingestion-design.md`

## The plans

| Part | Plan | Status |
|---|---|---|
| 1 | `2026-07-23-turn-closure-and-process-groups.md` | COMPLETE, merged on `swarm/kopos-v170/work` |
| 2 | `2026-07-23-part2-whisper-sidecar-and-contract.md` | planned |
| 3 | `2026-07-23-part3-ffmpeg-decoupling.md` | planned |
| 4 | `2026-07-23-part4-listen-loop.md` | planned |
| 5 | `2026-07-23-part5-barge-in.md` | planned |
| 6 | `2026-07-23-part6-camera-tool.md` | planned |

## The one seam: everything reaches the pipeline through mediaingress.Prepare

The single most important coherence property. Live audio (Part 4), the camera tool (Part 6), and
every existing channel all produce the SAME representation -- `mediaingress.Prepare` ->
`llm.ContentPart` -> `pipeline.Input`. No part adds a second ingestion path, and no part bolts
perception onto a channel. This is the KOP-36 (#268) requirement and it is enforced in each relevant plan by
a grep in the final gate task. A photo the agent took, a photo a user sent, and a spoken utterance
are the same kind of thing once inside the pipeline.

## Shared seams, and which part owns each (no duplication)

| Seam | Owned by | Consumed by | The DRY rule |
|---|---|---|---|
| `audiocapture.Provider` (streaming PCM) | Part 3 | Part 4 | Part 4 never spawns ffmpeg itself; it pulls frames from the provider |
| `ResolveFFmpeg` (one resolver) | Part 3 | Parts 2, 4, 6 (via camera) | The two duplicate resolvers are deleted in Part 3; nothing resolves ffmpeg any other way after |
| `voice.Transcriber` (incl. the whisper sidecar) | Part 2 | Part 4 | Part 4 depends on the interface, not the sidecar; exec-per-call still satisfies it |
| `mediaingress.Prepare` | pre-existing | Parts 4, 6 | The only pipeline entry; neither part hand-builds a bypassing `pipeline.Input` |
| frame -> `llm.ContentPart` conversion | pre-existing (factor if private) | Part 6 | Part 6 reuses it; if it is private, Part 6 factors ONE shared function, never a second |
| `finalizeTurn` / `turn_interruptions` / process groups | Part 1 (done) | Part 5 | Part 5 populates the columns Part 1 left defaulted; it does not add a parallel closure |
| `TurnCanceller` | Part 5 | Part 5 (listen) | The only way to cancel a turn from outside; Part 4's session gets barge-in through it in Part 5 |
| bundled-sidecar contract | Part 2 | Parts 2 (whisper), and retroactively the two llama.cpp hosts | One contract, not per-sidecar rules; the enforcement is one test |

## The bundled-sidecar naming law (spans Parts 2 and the existing hosts)

Every bundled sidecar: a friendly process name (`bundled-<engine>.cpp`), defined ONCE, in its owning
package, with NO cross-package mirror held together by a drift test; an explicit engine/model pinned
by bytes; coherence-validated before runtime; readiness that probes the endpoint not the config; a
loud fallback; mechanic coverage on day one; every output naming the engine and model. Part 2 writes
this as `TestBundledSidecarContract` and brings the chat and embedder hosts under it, so the law is
enforced by one test over a registry rather than restated per sidecar. whisper NEVER enters the
model/provider namespace -- it is a `voice.Transcriber`, which is what keeps it off routing,
fallbacks and the drift-prone name-mirror that caused the original bundled/bundled-chat mess.

## Turnkey is a property of the whole, not any one part

`[listen] enabled = true` works end to end only if every prerequisite along the path provisions or
defaults: whisper binary + model (Part 2, provisioned + pinned), ffmpeg (Part 3, prerequisite with an
actionable install prompt), input device (Part 4, auto-selected default), wake phrase (Part 4,
shipped default). No part may ship a step that requires manual setup the others assumed away. The
turnkey table in the spec is the checklist; each part's config task is where its row is satisfied.

## Recommended build order

Part 1 is done. Then:

1. **Part 3 (ffmpeg decoupling)** -- foundational, unblocks Part 4's capture, small and independently
   valuable (deletes a duplicate resolver today).
2. **Part 2 (whisper sidecar + contract)** -- the heaviest, and the one that establishes the
   bundled-sidecar law the codebase needs regardless of KOP-36 (#268).
3. **Part 4 (listen loop)** -- consumes Parts 2 and 3.
4. **Part 5 (barge-in)** -- consumes Parts 1 and 4; the highest-risk control flow, built once the
   loop it interrupts exists.
5. **Part 6 (camera tool)** -- independent; can slot in any time after Part 3 (for the better ffmpeg
   error), and is the smallest.

Parts 3 and 6 are the low-risk bookends; Parts 2, 4, 5 are the substance and depend on each other in
that order.

## What every plan shares (so no plan re-states it wrong)

All six carry the same Global Constraints block: the `just lint && go test` gate, the
Architext-with-the-change hook, the no-sleep/no-em-dash/no-marker/500-line/dead-export gates, and
`textutil.TruncateBytes` for truncation. These are the repo's standing gates, copied verbatim into
each plan so an implementer working one part in isolation cannot trip a gate the others knew about.

## Coherence checks to run when the last part lands

- `grep -rn "pipeline.Input{" internal/listen internal/agent/tools` -- every construction derives from
  a `mediaingress.Result`.
- `grep -rn "resolveFFmpegExecutable\|LookPath(\"ffmpeg\")" internal/` -- returns nothing but the one
  `ResolveFFmpeg`.
- `TestBundledSidecarContract` -- all sidecars, all nine requirements, no unjustified exemption.
- No capture path outside a tool or the listen session: `grep -rn "\.Capture(\|audiocapture" internal/ cmd/`.
