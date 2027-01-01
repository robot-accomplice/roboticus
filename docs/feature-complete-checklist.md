# Feature-Complete Checklist

This document defines the minimum contract for calling Roboticus feature-complete
for the frozen `v0.11.4` migration baseline and for any release that claims the
post-parity feature wave is ready to ship.

It works together with:

- [docs/migration-release-policy.md](migration-release-policy.md)
- [docs/regression-test-matrix.md](regression-test-matrix.md)
- [docs/release-ceremony.md](release-ceremony.md)
- [docs/testing/release-procedure.md](testing/release-procedure.md)

## Core Rule

Feature-complete does not mean "most code landed."

It means all required release-scope behavior is:

- implemented
- architecture-owned
- documented
- regression-covered
- auditable through real runtime evidence
- reflected truthfully in release/install/update surfaces

If any item below is still open, the release is not feature-complete.

## Baseline Contract

1. The frozen Rust baseline remains `roboticus v0.11.4`.
2. No required baseline capability is omitted, silently degraded, or replaced
   by placeholder behavior.
3. Any intentional deviation is explicitly documented and excluded from parity
   claims.

## Architecture Contract

1. Cross-cutting behavior lives in owned subsystems, not ad hoc route or UI
   logic.
2. Routes remain thin connectors.
3. Public `/api/**` routes are not treated as the application's internal bus.
4. Browser, tool, memory, routing, and release-control seams remain explicit
   enough to support future roadmap work without hard-coded dead ends.

## Documentation Contract

The following must exist and be current for the target release:

1. Release notes: `docs/releases/vX.Y.Z-release-notes.md`
2. Changelog section: `CHANGELOG.md`
3. Regression coverage updates: `docs/regression-test-matrix.md`
4. Architecture docs updated for any changed seam or accepted deviation:
   - `docs/architext/data/**` (run `architext validate`)
   - `docs/architecture-rules-diagrams.md`
5. Site changelog/update payload prepared for `roboticus-site`

## Behavioral Contract

1. The agent must not claim tool execution, file creation, browsing capability,
   or sandbox denial without evidence.
2. Useful imperfect answers are preferred over empty/canned fallback, but
   unsupported certainty and false completion are not allowed.
3. Continuation after unresolved next steps must work from structured state, not
   magic phrases.
4. Inspection/reporting answers must carry observed facts, not only generic
   prose.

## Runtime Truth Contract

1. Provider/model health, tool availability, queue state, and observability
   surfaces must distinguish runtime truth from static configuration.
2. Empty or unavailable operator surfaces must fail honestly, not render
   fabricated healthy/default states.
3. Runtime version reporting must come from one shared version seam.

## Benchmark And RCA Contract

1. Benchmark rows distinguish model efficacy from validity incidents.
2. Named-model exercise remains a hard direct-measurement path:
   no silent fallback, fan-out, or route substitution.
3. RCA classifications remain row-level, explicit, and auditable.
4. Provider request-shape defects are not misclassified as availability defects.

## Memory Contract

1. Memory influence remains ternary rather than binary.
2. Derivable facts do not gain durable confidence as if they were observed
   truths.
3. Derived memory index/FTS rows do not outlive active source-memory state.
4. Destructive cleanup requires targeted evidence, not vague suspicion.

## Install / Upgrade Contract

1. Public install/update entrypoints remain intact.
2. Binary replacement is not poisoned by optional provider/skill refresh unless
   the operator explicitly requested strict refresh.
3. `upgrade all` and `mechanic --repair` share deterministic cleanup semantics
   for known drift classes.
4. Release-shaped binaries must report the actual stamped version, not `dev`.

## Test-Evidence Contract

Required gates are defined in [docs/regression-test-matrix.md](regression-test-matrix.md)
and [docs/testing/release-procedure.md](testing/release-procedure.md).

At minimum, feature-complete releases require:

- unit coverage
- architecture fitness coverage
- integration / route coverage
- smoke validation
- any release-scoped soak / behavioral batteries
- release/install/upgrade audit evidence

## v1.0.8 Release-Scope Closure

For `v1.0.8`, feature-complete additionally requires the release-gate items in
[docs/releases/v1.0.8-release-notes.md](releases/v1.0.8-release-notes.md#release-gate)
to be satisfied, including:

1. stricter live behavior soak assertions for promissory execution and
   count-only answers
2. benchmark/RCA validity closure or explicit efficacy exclusion
3. executable coding checks for the active canonical coding prompt set where
   feasible
4. tests for canned-response / overconstraint regressions
5. tests protecting memory-confidence semantics
6. provider-pack precedence tests
7. known-good and known-unavailable Ollama validation after classification fixes
8. idempotent `upgrade all` / `mechanic --repair` cleanup proof
9. explicit GHSA-vq9m-v9vw-xxjx upgrade-path disposition proof
10. updated release notes, architecture docs, regression matrix, and site
    changelog

## Exit Condition

A release is feature-complete only when every required item above is satisfied
with current evidence in the repo and in the release-validation record.
