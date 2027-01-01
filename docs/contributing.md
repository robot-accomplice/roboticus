# Contributing to Roboticus

Canonical developer guide for humans and AI assistants. **Documentation hub:** [docs/README.md](README.md).

## Build and test

```bash
go build ./...              # Build all packages
go test ./...               # Run full test suite
go test -v -run '^TestSmoke_' .  # Live smoke test (boots server, hits all endpoints)
go vet ./...                # Lint
go test ./cmd/ ./internal/parity/  # Feature-parity contract + resolved-gap tests
```

## Local model for the dev instance

The dev instance (`~/.roboticus-dev`) keeps a capable local MoE pinned so gates that need real local
cognition can run without a fresh multi-gigabyte download each time:

```bash
go run . models catalog install unsloth/Qwen3-30B-A3B-Instruct-2507-GGUF \
  --file Qwen3-30B-A3B-Instruct-2507-Q4_K_M.gguf --config ~/.roboticus-dev/roboticus.toml
```

`models catalog install` SHA-verifies the download and pins it as the dev instance's local chat host.
**Pinning is what keeps it**: an unreferenced weight is an `orphan-gguf` reclaim candidate, so a model
installed only against a scratch config reads as orphaned from every real instance's point of view.

Serve it through llama.cpp with **full Metal offload**:

```bash
~/.roboticus/embedder/bin/llama-server \
  -m ~/.roboticus-dev/embedder/Qwen3-30B-A3B-Instruct-2507-Q4_K_M.gguf \
  --host 127.0.0.1 --port 11500 -c 8192 -t 6 --jinja --no-mmap
```

Two measured cautions, both of which cost real time to learn:

- **Do not pass `--cpu-moe` on Apple Silicon.** It is correct on the CUDA box, where VRAM and system
  RAM are separate pools. On unified memory there is no separate pool to win back, only the
  CPU-matmul penalty: measured **0.6 tok/s with the flag against ~22 tok/s without it**, a 37x loss.
- **Wait for the model NAME, not the port.** `llama-server` binds its port before the weights finish
  loading, so a port check reports ready while the model is still loading. Poll
  `/v1/models` until it names the model.

Why this model: on the config-explainability sample it scores 19/20 against 14/20 for a dense 7B and
10/20 for a 3B, while running FASTER than the 7B (~3B active parameters of 30B total).

MLX is deliberately not used on macOS. `ml-explore/mlx#3186` (Apple Feedback FB22091885) is an OPEN
kernel-panic bug whose heaviest reproducer is MoE inference, and an independent report measured MLX
30-55% faster than llama.cpp yet abandoned it after panicking within 10 minutes of real traffic.

## Operating principles

- Control flow is hierarchical by default: operators direct orchestrators, orchestrators direct subagents, subagents execute bounded work and report results upward, and orchestrators analyze and repackage results for operators.
- Subagents are execution workers, not operator-facing personas. They should default to zero personality and prove work with concrete evidence, artifacts, or observations from the current run.
- Subagents must never report directly to operators, including scheduled or cron-triggered subagent work. Scheduled subagent output is still input to orchestration, not a substitute for operator-facing reporting.
- **Orchestrator vs subagent split**: The orchestrator is operator-facing and may carry a budgeted personality layer. Subagents are not operator-facing; they exist to execute bounded delegated work and report back to the orchestrator.
- **Subagents default to zero personality**: Subagents should not inherit the orchestrator's personality, operator-context, or broad directive footprint by default. Any subagent prompt shaping must be task-local, minimal, and justified by execution need rather than style.
- **Determinism over style for subagents**: Subagent optimization targets are correctness, bounded execution, and clear structured results. Human-facing tone, voice, and persona are orchestrator concerns unless a subagent explicitly requires otherwise.

## Product rules (non-negotiable)

**No canned user- or operator-facing prose:** Do not append, substitute, or inject fixed templates into agent answers, guard chains, tool wrappers, or API responses unless there is literally no alternative (for example, a mandatory protocol body required by an external spec). Ground explanations in model output, tool results, structured errors, logs, or telemetry—not boilerplate blocks.

See [ARCHITECTURE.md](../ARCHITECTURE.md) §0 and [architecture_rules.md](../architecture_rules.md) §4.0.

## Architecture

- **Connector-Factory pattern**: All business logic lives in `internal/pipeline/`. Channel adapters and HTTP routes are thin connectors.
- Route handlers in `internal/api/routes/` must **not** import `internal/agent` directly—use interfaces or pass through pipeline. The architecture test (`architecture_test.go`) enforces this.
- All pipeline invocations should use `pipeline.RunPipeline()` (the package-level wrapper), not `p.Run()` directly.

## Architecture and documentation ordering

- Start with architecture; follow with documentation; then code.
- If a change introduces or materially alters an architectural seam, ownership boundary, lifecycle policy, or cross-layer control flow, update the Architext architecture data (`docs/architext/data/**`; run `architext validate`) and `docs/architecture-rules-diagrams.md` before the change is considered complete.

## Lessons learned

### Connector-Factory architecture enforcement

The `internal/api/routes` rule in `internal/archfitness/importgraph_test.go` (`layerRules`) catches direct imports of `internal/agent` in route handlers. When adding new routes that need agent types (like approvals), use interfaces in the `routes` package instead of importing agent directly.

### SQLite schema: inline vs separate tables

The scheduler lease system originally referenced a nonexistent `cron_leases` table. The correct approach is using inline `lease_holder`/`lease_expires_at` columns on the `cron_jobs` table with atomic `UPDATE` for contention safety.

SQLite `ALTER TABLE ADD COLUMN` works for adding columns with defaults but does not support `RENAME COLUMN` in older versions.

### Verifying feature parity

Parity against the reference Rust CLI is enforced by tests, not a runtime command. (The old `parity-audit` command was removed as vestigial dev tooling — it used keyword matching and produced many false positives where the Go implementation used different naming.) Parity is verified by:

- `go test ./cmd/` — CLI contract parity (`cli_contract_test.go`) and the no-placeholder guard (`parity_placeholder_test.go`).
- `go test ./internal/parity/` — resolved-gap regression tests.
- [parity-forensics/parity-ledger.md](parity-forensics/parity-ledger.md) — the authoritative parity surface (per-system status and remaining gaps).

When a gap is flagged, verify manually before implementing — the Go implementation often uses different naming. Example: `hybrid_search` was flagged as missing but existed in `retrieval.go` under a different function name.

### Existing code before writing new

Always check for existing implementations before writing new code. The plugin system (`script.go`) already had a full `ScriptPlugin` with `ExecuteTool`, but the (since-removed) parity audit flagged it as missing because the registry lacked `ScanDirectory`.

### Test infrastructure

- `testutil.TempStore(t)` creates an isolated SQLite DB per test—use it for all DB-touching tests.
- `testutil.MockLLMServer(t, handler)` creates a mock LLM endpoint for integration tests.
- Session creation may return 201 (not 200)—use flexible status assertions.

#### No `time.Sleep`-then-assert (flaky-test guard)

A fixed `time.Sleep` followed by an assertion on async/background state is the #1
source of flaky CI (it broke #114/#115). To wait for async work, **poll the
observable condition** with `assert.Eventually(cond, 10*time.Second, 20*time.Millisecond)`;
for a watched file, write atomically (temp + `os.Rename`). A `time.Sleep` is only
appropriate when the duration itself is the behavior under test (TTL / timeout /
debounce / rate-limit). CI runs `scripts/check-test-sleeps.sh`, which fails if any
`*_test.go` gains a `time.Sleep` beyond the reviewed baseline
(`scripts/test-sleeps-baseline.txt`). If a new sleep is genuinely warranted, run
`scripts/check-test-sleeps.sh --update` and commit the baseline change in the same PR.

`scripts/local-ci.sh` runs `scripts/check-dead-code.sh`. It maps the call graph with
`magma` and fails when a symbol becomes dead (no caller) or test-only (a non-test
symbol that only tests reach) and is not in `scripts/dead-code-baseline.txt`. Delete
the dead code, or wire the test-only code into production. If magma is wrong (it cannot
see a call made only through a closure), confirm with `grep`, then run
`scripts/check-dead-code.sh --update` and commit the baseline change in the same PR.

### Config changes

New config sections must be added to `internal/core/config.go` in the `Config` struct **and** given defaults in `DefaultConfig()`.

Environment overrides use the `ROBOTICUS_` prefix (e.g. `ROBOTICUS_SERVER_PORT=8080`).

### Go module dependencies (not exhaustive)

- `github.com/coder/websocket` — WebSocket (EventBus + CDP sessions)
- `github.com/charmbracelet/bubbletea` — TUI (`roboticus tui`)
- `github.com/charmbracelet/lipgloss` — TUI styling

## Key file locations

| Concern | Path |
|---------|------|
| Pipeline entry point | `internal/pipeline/pipeline.go` |
| Route registration | `internal/api/server.go` |
| DB schema + migrations | `internal/db/schema.go`, `internal/db/migrations/` |
| Config struct | `internal/core/config.go` |
| Agent loop | `internal/agent/loop.go` |
| Memory retrieval | `internal/agent/retrieval.go` |
| LLM routing | `internal/llm/router.go` |
| Channel adapters | `internal/channel/` |
| CLI commands | `cmd/` |
| Smoke test | `smoke_test.go` |
| Test infrastructure | `internal/testutil/` |
| Pipeline traces | `internal/pipeline/trace/trace.go` |
| Log ring buffer | `internal/api/logbuffer.go` |
| Memory analytics | `internal/api/routes/memory_analytics.go` |
| MCP client | `internal/mcp/` |
| Plugin API routes | `internal/api/routes/plugins.go` |
| Trace API routes | `internal/api/routes/traces.go` |
| Memory architecture spec | `docs/memory-architecture-spec.md` |

## Release checklist (mandatory every release)

Complete **all** of these before the release PR merges:

1. **Release notes**: `docs/releases/v{X.Y.Z}-release-notes.md` — summary, changes table, test coverage, file diff
2. **Architext architecture + Release Truth**: `docs/architext/data/**` — update nodes/flows for any architectural change and flip the release status/`releasedAt` under `releases/`; run `architext validate` (do not run `architext doctor` against release data — it corrupts `releases/index.json` in non-tty)
3. **Architecture diagrams**: `docs/architecture-rules-diagrams.md` — update if architectural patterns changed
4. **Regression test matrix**: `docs/regression-test-matrix.md` — add rows for every new regression test
5. **Site changelog**: `roboticus-site/src/lib/changelog-updates.ts` — release entry with geek + layman text
6. **Spec docs**: Update affected specs (e.g. `docs/memory-architecture-spec.md`)
7. **Product-knowledge pack**: `docs/product-knowledge/manifest.json` and its source-backed docs — bump the `release` marker, point time-anchored sources (e.g. release-notes) at this release, and document any new user-facing capability/behavior in the referenced wiki/doc (the manifest stores no derivable content; the source docs are authority). Internal-only behavior needs no pack surface. Verify manifest source paths resolve and the productknowledge/manifest tests pass.

> **The gate list lives in [`docs/release-runbook.md`](release-runbook.md), which is GENERATED from
> `scripts/release_gates.py`.** Every gate is individually runnable with `just gate <id>`;
> `just gates` lists them and `just gate-phase <phase>` runs a phase in ceremony order.
> This file deliberately does not restate the commands: they lived in four places that
> disagreed, and the disagreement reached a release candidate as a data race.

8. **Slop audit**: run the global `/slop-ferret` skill (operator-invoked; an agent cannot run it) against the release diff on the frozen release branch, BEFORE the soak. It reads the diff adversarially for work that looks finished and is not — features nothing calls, tests that cannot fail, comments claiming behaviour the code lacks, guards whose condition can never be true. Severity is a property of each class and lives in that skill's lexicon (`~/.claude/skills/slop-ferret/references/ai-slop-lexicon.md`); it is not restated here, because a second authority for severity is how two identical data sets produced rates 8% apart. The mechanical half (`go test . -run TestSlopAudit`) runs in the normal suite AND as the final gate of the `release-prep` sequence — last, because it checks the release's own workmanship rather than the product. It does not replace the read.

Skipping any item is a release defect.

Version selection must follow the normative SemVer policy in
[docs/releases/versioning-policy.md](releases/versioning-policy.md): planned
feature slates use `MINOR`, and hotfixes use `PATCH`.

## Release ceremony

- **Executable runbook (order of steps):** [testing/release-procedure.md](testing/release-procedure.md)
- **Objectives and control-plane narrative:** [release-ceremony.md](release-ceremony.md)

Before starting, read the release procedure. Do not improvise the sequence. In particular:

- The **slop audit** and the **ABORT premortem** both run on the FROZEN release branch before the soak, not after it. Both exist to stop a soak cycle being spent proving a known-broken change; running either afterwards wastes the cycle it was meant to protect
- Release branch PR goes to `develop` first
- `develop` is audited and green before PR to `main`
- Tag creation happens only after merge to `main`
- Release monitoring includes artifacts, site sync, fingerprinting, and install verification
- Two release gates are **local-only** (no CI mirror, since CI has no Ollama): `roboticus models embedder-check` (reachability) and `bash scripts/run-embedder-soak.sh` (the embedder behavioral soak, which fails loud if the soaks skip rather than exercise the real embedder). Run both on a host with the embedder provisioned before the ceremony — see the `release-prep` skill (gates 10–11)

Late-cycle fixes: rerun the exact failing local gate plus formatting/lint and affected package tests before pushing. If the fix changes the release path after a branch advanced, resume from the correct earlier gate. Release publication must use one explicit tag authority; CI/release workflows must not rely on `@latest` for security tooling; the workflow should self-evaluate the published release object. Keep the local `golangci-lint` release-gate version and the pinned CI action version synchronized.
