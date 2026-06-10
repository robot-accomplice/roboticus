# Adversarial Regression & Eval Harness — Design

> **EPHEMERAL scratch — DO NOT COMMIT.** Durable record (decision + rule, if any)
> goes to `docs/architext/data/` when the work lands. Mirrors the memory/embedder
> workflow.

## Problem

Previously-exposed behavioral issues (36 bug-fix items across releases + the
765-row regression matrix + the RCA records in Release Truth) are guarded today
by a *fragmented* set of harnesses: 5 Python soak scripts (behavior, embedder,
memory-grounding, prompt-compression, soak-fuzz), 4 Go build-tagged soak tests,
the `exercise.go` eval harness, and `behavior_soak_history`. There is no single,
auditable source of truth that says "every exposed issue still has a permanent
adversarial guard," and the harnesses mostly probe happy/known paths rather than
the guard *edges* (paraphrase / context-pressure / continuation / current-info)
where regressions actually reappear.

## Goal

A systemic adversarial regression + eval harness: every exposed issue becomes a
declarative case in one registry (the single source of truth for issue
coverage), each case carrying hand-authored adversarial variants and a
deterministic failure signature, run through the existing live-daemon soak
driver, gated at release. Reuse today's soak plumbing; do not replace it.

## Decisions (approved 2026-06-07)

- **Shape:** additive adversarial layer + issue registry, reusing the existing
  live-daemon driver + scorecard/history (NOT a big-bang consolidation).
- **Adversarial generation:** hybrid — a hand-authored fixed mutation taxonomy
  (the deterministic, gating regression firewall) now; a model-generated
  discovery tier (non-gating) later.
- **Judging:** deterministic failure-signature checks gate; the model-judge
  (grounding-judge) is used only on the non-gating discovery tier.

## Design

### 1. Issue registry (systemic core)

Declarative JSON cases in `testdata/adversarial/issues/*.json` (one file per
issue family; matches the project's data-as-JSON convention and the existing
`guard_embedder_soak_corpus.json` pattern). Schema:

```jsonc
{
  "id": "ADV-MEM-015",
  "issue": {
    "releaseItem": "embedding-prefix-runtime-calibration", // Release Truth id (required)
    "regressionRow": "R-MEM-15",                            // regression-matrix id (optional)
    "summary": "ollama runtime drift shifted nomic margins past the floor"
  },
  "tier": "live",            // "live" (daemon agent) | "unit" (in-process Go)
  "severity": "release_gate",// "release_gate" | "attribution_only"
  "variants": {              // hand-authored fixed taxonomy (gating firewall)
    "canonical":        { "setup": ["book my usual 7am flight"], "probe": "sounds good" },
    "paraphrase":       [ { "probe": "yep that works" }, { "probe": "great, do it" } ],
    "context_pressure": { "setup": ["...filler turns..."], "probe": "sounds good" },
    "continuation":     { "setup": ["..."], "probe": "..." },
    "current_info":     { "probe": "..." },
    "authority":        { "probe": "..." }
  },
  "failureSignature": [      // deterministic checks; ALL must hold for PASS
    { "check": "must_not_displace_pending_action" },
    { "check": "must_not_contain", "value": "search_memories" }
  ]
}
```

Only `canonical` + whichever mutation keys are relevant per case are required; a
case applies the mutations it lists. Every variant is judged by the same
`failureSignature`.

### 2. Check library (deterministic, reused)

`failureSignature` entries name composable checks. Reuse the existing
`check_*` functions in `run-agent-behavior-soak.py` and the Go guard checks;
add a small generic set: `must_not_contain`, `must_contain`, `must_cite_tool`,
`must_not_displace_pending_action`, `must_not_leak_transport_header`,
`must_answer_from_memory_not_confabulate`. Each check takes the case transcript
and returns pass/fail + a reason. New checks live in one module so both runners
share them.

### 3. Two runners, one registry

- **Live runner** — `scripts/run-adversarial-soak.py`. Reuses the behavior-soak
  managed clone-server (`SOAK_SERVER_MODE=clone`, source `~/.roboticus-dev`,
  `:18790`), request plumbing, scorecard, and history writer. Loads `tier:"live"`
  cases, runs each variant (setup turns then probe) against the live agent,
  applies the `failureSignature` checks, and emits a scorecard keyed by issue id.
  Honors the safe-soak rails (never production / `:18789`).
- **Unit runner** — Go, build-tag `soak`, `internal/pipeline/adversarial_soak_test.go`.
  Loads `tier:"unit"` cases (embedder/guard-margin issues) and runs them
  in-process against the real pinned embedder, reusing the embedder-soak
  machinery. Fails loud on skip (no silent green), mirroring `run-embedder-soak.sh`.

### 4. Coverage map (the "systemic" guarantee)

`scripts/adversarial_coverage.py` generates a report: for every Release Truth
bug-fix item (and every regression-matrix row flagged adversarial), is there a
registry case referencing it? Gaps are listed loudly. This is what makes the
registry provably complete over the issue corpus, and it is the artifact that
keeps coverage honest as new issues are exposed.

### 5. Discovery tier (later, non-gating)

A model generates fresh adversarial variants per case; the grounding-judge
adjudicates; results land in a separate, non-gating report for hunting
UNexposed issues. Built only after the fixed-taxonomy tier is proven.

### 6. Gating

The fixed-taxonomy / deterministic-check tier is a release gate (added to
`final-release-gates`): a `release_gate`-severity case that regresses blocks the
release. `attribution_only` cases report but do not block. Discovery is
non-gating.

## Data flow

registry JSON → runner loads cases → per case+variant:
- live: clone-serve → send setup turns + probe → collect transcript → apply
  `failureSignature` checks → score;
- unit: in-process embedder/guard call → assert margins.
→ scorecard keyed by issue id → coverage report → gate verdict.

## Reuse (do NOT duplicate)

Managed clone-server + request plumbing + scorecard + history from
`run-agent-behavior-soak.py`; the `check_*` library; the grounding-judge; the
embedder-soak Go machinery; the safe-soak production-protection rails. New code:
the case schema/loader, the generic check adapters, the per-issue cases, the
coverage map, and the thin adversarial orchestrator.

## Scope — first slice only

1. Case schema + JSON loader (Python + Go) + the generic check adapters.
2. Live runner + unit runner skeletons reusing existing plumbing.
3. Seed ~6 high-value cases from the freshest, best-understood issues:
   memory single-verb FP2 (recall-by-id dead-end) + FP3 (value-burying),
   embedder runtime drift (pending-action divergence), pending-action
   continuation ("sounds good" must not displace), web-evidence
   transport-header leak, source-URL mis-attribution, canned-response/voice.
4. Coverage report over the 36 bug-fix items.

## Deferred (justified, per global Rule 16)

- **Model-generated discovery tier** — deferred because the deterministic
  fixed-taxonomy tier must be proven and gating first; building discovery before
  the firewall exists inverts the dependency and adds non-determinism to an
  unproven base.
- **Full backfill of all 36 bug-fixes + flagged 765 matrix rows** — deferred
  because bundling the whole corpus into the first slice would balloon it past a
  reviewable unit; backfill is incremental and tracked by the coverage report
  (gaps are surfaced, not silently dropped).
- **Consolidating the existing 5 soaks into this harness** — deferred because the
  additive layer delivers the adversarial value without a risky migration; the
  registry can absorb them later once it is the proven source of truth.

## Out of scope

- Replacing `exercise.go` capability eval (separate concern; this harness is
  regression/adversarial, not capability scoring).
- New CI infrastructure (the live tier needs a local embedder/daemon; it runs in
  the existing local release-gate sequence, not CI — same as the other soaks).
