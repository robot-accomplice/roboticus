# Roboticus — local tasks aligned with `.github/workflows/ci.yml`
#
# CI uses the newest golangci-lint release (see workflow); scripts/golangci-pin.sh requires the
# same one locally. Install: go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest
#
# golangci-lint refuses to load its config when the Go version it was built with is lower than
# the version the module targets, so an old build breaks when go.mod moves. The same coupling
# bites other tools: govulncheck v1.4.0 was
# built with go1.26 and failed every package on this go1.27 module with "package requires newer
# Go version", which reads as a scan result and is a stale binary. Check the tool's BUILD Go, not
# its runtime Go, when a tool reports something odd about the whole tree at once.
# Parity audit is a local/release helper, not part of CI.
#
# Requires: Go (version from go.mod), golangci-lint, govulncheck (`go install golang.org/x/vuln/cmd/govulncheck@latest`)

set shell := ["bash", "-euo", "pipefail", "-c"]

default:
    @just --list

# Replicates the GitHub Actions CI workflow (sequential; jobs run in parallel on CI).
ci-test: lint test smoke fuzz-ci soak-fuzz soak-guards architecture build-ci security

# Back-compat alias for the shorter historical recipe name.
ci: ci-test

# Local/release superset that also includes the parity audit.
ci-plus: ci-test parity-audit

# --- Release gates: one registry, atomically invocable ---------------------------------
#
# Every gate's COMMAND lives in scripts/release_gates.py and nowhere else. These recipes
# delegate. They used to restate the commands, which is how `test` came to run -timeout 20m
# against CI's 30m, `fuzz-ci` came to call `go test -fuzz` where CI calls scripts/ci-fuzz.sh,
# and the plain `go test ./...` habit hid a data race that CI's -race caught.
#
#   just gates                 list every gate
#   just gate test             run exactly one
#   just gate-phase fast       run a phase in ceremony order
#   just gate-parity           assert no gate has drifted from ci.yml
#   just release-plan          print the whole ceremony, run nothing

gates:
    uv run python scripts/release_gates.py --list

# The optional version is what makes the five tag-phase gates runnable here. Without it
# they SKIP, and the runner used to exit 0 on a skip -- so `just gate-phase tag` reported
# success for gates it had never run. The runner now exits 2 (INCOMPLETE) on a skip.
gate id version="":
    uv run python scripts/release_gates.py --only {{id}} {{ if version == "" { "" } else { "--version " + version } }}

gate-phase phase version="":
    uv run python scripts/release_gates.py --phase {{phase}} {{ if version == "" { "" } else { "--version " + version } }}

gate-parity:
    uv run python scripts/release_gates.py --parity

release-plan:
    uv run python scripts/release_gates.py --phase all --dry-run

# Regenerate docs/release-runbook.md from the gate registry. The runbook is GENERATED; the
# TestReleaseRunbookIsNotStale byte-diff gate fails until this is re-run, exactly as
# docs/CONFIG.md already works.
gen-release-runbook:
    uv run python scripts/release_gates.py --emit-runbook

# --- CI stages (also usable standalone) ---

lint:
    go vet ./...
    bash scripts/check-test-sleeps.sh
    bash scripts/golangci-pin.sh ./...

# It adds the steps `ci-test` leaves out: the cross-compile matrix and release-gate parity.
# Use `ci-test` instead to reproduce one stage, because it stops at the first failure.
# Every CI check in one run; continues after a failure and reports every failing step.
local-ci:
    bash scripts/local-ci.sh

# Dashboard browser tests in headless Chrome (set ROBOTICUS_CHROME if Chrome is not found).
# Add -update-app-fingerprint after an intended App change.
browser-test *args:
    go test -tags browser -run '^TestBrowser_' -count=1 -timeout 10m ./internal/api/ {{args}}

# Run this before a batch, not `local-ci` after every commit. A stale generated artifact
# otherwise fails inside `go test -race ./...`, half an hour into a local-ci run.
# The three generators plus the cheap guards, in about 40 seconds.
precheck:
    bash scripts/precheck.sh

test:
    go test -race -coverprofile=coverage.out -covermode=atomic -timeout 30m ./...

# Same flags as CI `test` job; writes coverage.out + browsable coverage.html and prints total %.
coverage:
    #!/usr/bin/env bash
    set -euo pipefail
    go test -race -coverprofile=coverage.out -covermode=atomic -timeout 30m ./...
    go tool cover -html=coverage.out -o coverage.html
    echo ""
    echo "coverage.html (open in a browser)"
    go tool cover -func=coverage.out | tail -1

smoke:
    go test -v -run '^TestSmoke_' -timeout 120s .

architecture:
    go test -v -run TestArchitecture ./internal/api/

# Short fuzz run (10s per target), matching the `fuzz` job in ci.yml
fuzz-ci:
    #!/usr/bin/env bash
    set -euo pipefail
    go test -run='^$' -fuzz=FuzzInjectionDetector_CheckInput -fuzztime=10s ./internal/agent/
    go test -run='^$' -fuzz=FuzzInjectionDetector_Sanitize -fuzztime=10s ./internal/agent/
    go test -run='^$' -fuzz=FuzzTelegramFormatter -fuzztime=10s ./internal/channel/
    go test -run='^$' -fuzz=FuzzSignalFormatter -fuzztime=10s ./internal/channel/
    go test -run='^$' -fuzz=FuzzWhatsAppFormatter -fuzztime=10s ./internal/channel/
    go test -run='^$' -fuzz=FuzzValidateE164 -fuzztime=10s ./internal/channel/
    go test -run='^$' -fuzz=FuzzIsValidCronExpression -fuzztime=10s ./internal/schedule/
    go test -run='^$' -fuzz=FuzzMatchesCron -fuzztime=10s ./internal/schedule/

parity-audit:
    #!/usr/bin/env bash
    set -euo pipefail
    if [[ -n "${SKIP_PARITY:-}" ]]; then
        echo "Skipping parity audit (SKIP_PARITY is set)"
        exit 0
    fi
    if [[ ! -d _kopos ]]; then
        echo "error: parity audit needs ./_kopos (clone Outrider-Labs/kopos-engine) or set SKIP_PARITY=1" >&2
        exit 1
    fi
    go run . parity-audit --roboticus-dir=_kopos

# Soak + longer fuzz window; matches `soak-fuzz` job env in ci.yml
soak-fuzz:
    SOAK_ROUNDS=2 FUZZ_SECONDS=20 bash scripts/run-soak-fuzz.sh

# Guard scripts for the soak HARNESS itself: they pin the grading rules the release gate
# depends on (proof-status accounting, framework-authored turns, the chat-host and
# baseline-primary preflights). They run in seconds and need no instance.
#
# These existed for weeks and NOTHING invoked them -- not CI, not the justfile, not a shell
# script. That is why a #437 defect could be reported fixed while a sibling site kept it:
# the tests that would have caught it were never executed. A guard nothing runs is the
# defect class this repo already tracks, applied to its own test suite.
soak-guards:
    bash scripts/run-soak-guards.sh

# Full release behavioral-soak suite: serialized, DeepSeek-routed, gate-on-resolution,
# unified scorecard. Needs the dev/test instance and DeepSeek credentials. The release gate.
# NOT Ollama: this said "needs Ollama" long after the local legs moved to the bundled
# sidecars, and run-release-soak-suite.py states plainly that the suite has no Ollama
# dependency. An absent Ollama would have read as a blocked gate on a host that could run.
soak-suite:
    python3 scripts/run-release-soak-suite.py

# Print the serialized soak-suite plan without running anything.
soak-suite-plan:
    python3 scripts/run-release-soak-suite.py --dry-run

# Local-only core-functionality soak: the agent runs on NOTHING but the bundled
# sidecars (embedder + chat host) — Ollama uninstalled/down, no cloud — under
# sustained + concurrent turn pressure, asserting it does not fall back or collapse.
# Distinct from soak-suite (which routes to DeepSeek and needs Ollama for its embedder
# runner); this one REQUIRES Ollama stopped. The "uninstall Ollama, still run locally"
# gate.
local-sidecar-soak:
    bash scripts/run-local-sidecar-soak.sh

# Static linux/amd64 binary + version check; matches `build` job in ci.yml
build-ci:
    #!/usr/bin/env bash
    set -euo pipefail
    commit_sha="$(git rev-parse HEAD)"
    export CGO_ENABLED=0 GOOS=linux GOARCH=amd64
    go build -trimpath \
        -ldflags="-s -w -X roboticus/internal/version.Version=ci-${commit_sha:0:8} -X roboticus/cmd/internal/cmdutil.Version=ci-${commit_sha:0:8} -X roboticus/internal/daemon.version=ci-${commit_sha:0:8}" \
        -o roboticus .
    if [[ "$(uname -s)" == "Linux" && "$(uname -m)" == "x86_64" ]]; then
        ./roboticus version
    else
        file roboticus
    fi

security:
    govulncheck ./...

# --- Common development shortcuts ---

run-source log_level="INFO":
    ROBOTICUS_LOG_LEVEL={{log_level}} go run . serve

build:
    go build ./...

vet:
    go vet ./...

fmt:
    gofmt -w .

# Regenerate the embedded product-knowledge mirror (manifest + referenced docs) so the pack is
# available fully offline (#325). Run after changing the manifest or any referenced doc; the
# TestEmbeddedPackMatchesManifest drift gate fails until this is re-run.
gen-embedded-pack:
    bash scripts/gen-embedded-pack.sh

# Regenerate docs/CONFIG.md from the core.Config struct doc-comments (#325). The field
# doc-comments are the single source of truth; run after any config-struct change. CONFIG.md IS
# generated output, and the TestConfigDocIsNotStale byte-diff gate fails until this is re-run. Use
# without -write to preview on stdout.
gen-config-doc:
    go run ./cmd/gen-config-doc -write

check: build vet test

clean:
    rm -f coverage.out coverage.html roboticus parity-report.md
