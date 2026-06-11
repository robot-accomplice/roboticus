---
name: go-package-conventions
description: Background conventions for writing Go code in the roboticus repo — package layout, the *state pattern, file-size cap, concurrency rules, parity discipline, and the no-band-aids / fail-loud rules. Apply automatically whenever creating or modifying Go code in this repo.
user-invocable: false
---

# roboticus Go conventions

Apply these when writing or modifying Go in this repo. They encode standing project rules so new code is conformant by default. Conformance beats personal taste inside this codebase (CLAUDE.md rule 11).

## Package layout
- Domain logic lives under `internal/<domain>`; CLI surface under `cmd/`.
- This repo separates runtime logic from persisted state using a `*state` package convention: a domain package (e.g. `agency`, `agent`, `wallet`, `channel`, `session`) is paired with a `*state` package (`agencystate`, `agentstate`, `walletstate`, `channelstate`, `sessionstate`) that owns persistence/cached state. When adding a domain that persists state, follow this split — don't fold state handling into the domain package, and don't invent a different naming scheme.
- The agent reads cached state from the DB, not directly from live sources (e.g. wallet balance comes from the DB cache that a background loop persists, not a direct RPC call in the request path). Preserve that boundary.

## Code quality (standing rules)
- **~500-line cap per file.** If a file grows past it, split by responsibility rather than letting it sprawl.
- **No band-aids.** Every change must be an architecturally sound, systemic fix — not an ad-hoc patch. If a proper fix is out of scope, put it on the roadmap; do not ship a local hack.
- **No TODO/FIXME/HACK/STUB or intentional tech debt.** Do it now, or record it on the roadmap. Never leave a marker in the tree.
- **Fail loud.** Tool/operation failures must be surfaced to the user through their channel, never silently swallowed. Don't return a zero value and drop the error on a path the user is waiting on.
- **Surface conflicts, don't average them.** If two patterns contradict, pick the more recent / more tested one, apply it, and flag the other for cleanup.
- **Read before you write.** Check exports, immediate callers, and shared utilities before adding code (CLAUDE.md rule 8).

## Concurrency
- Follow *Concurrency in Go* patterns: propagate `context.Context`, use the `or-done` pattern when ranging over channels, and ensure every goroutine has a clear termination path. No goroutine leaks.

## Parity discipline
- Where this Go implementation mirrors the prior Rust implementation, match Rust's behavior exactly until parity is proven — do not improvise divergent behavior.

## Tests
- Tests must encode WHY behavior matters, not just WHAT it does (CLAUDE.md rule 9). A test that can't fail when the business logic changes is wrong.
- Financial/action-producing code needs a verification gate: outcomes must be backed by an actual check, never asserted from model output.

## Architecture documentation
- When a change affects architecture, data flow, persistence, external integrations, trust boundaries, deployment topology, observability, or major module responsibilities, update the relevant `docs/architext/data/**/*.json` and run `architext validate` before considering the task done. (The `architext-consistency` subagent can audit this.)

## Before you call it done
- Run the local gates: `gofmt -l` (must be empty), `go vet ./...`, `golangci-lint run ./...`, and `go test ./...` for the affected packages (`-race` where concurrency changed). The `/release-prep` skill runs the full pre-release gate sequence. Do not report work as complete on a red gate (CLAUDE.md rule 12).
