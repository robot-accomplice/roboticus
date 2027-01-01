#!/usr/bin/env python3
"""release_gates — the single registry of every release gate, and the runner for them.

    release_gates.py --list                 every gate, atomically invocable
    release_gates.py --only <id>            run exactly one
    release_gates.py --phase <phase>        run a phase in its declared order
    release_gates.py --dry-run --phase all  print what would run, run nothing
    release_gates.py --emit-runbook         regenerate docs/release-runbook.md

WHY THIS EXISTS. The gates lived in four places with different subsets: ci.yml, the justfile,
the release-prep skill's twelve-item prose checklist, and release-ceremony.md. They disagreed,
and the disagreements were invisible until they cost something:

  - the justfile ran `go test ./...` where ci.yml runs `go test -race`. A data race in
    internal/proc sat green locally for the life of the test and red in CI (2026-08-01).
  - the justfile ran `go test -fuzz` directly where ci.yml runs scripts/ci-fuzz.sh.
  - the justfile used -timeout 20m where ci.yml uses 30m.

A gate that is weaker than CI is not a weaker gate, it is a gate that always passes. So the
COMMAND lives here once, every runner calls this, and `parity` asserts each CI-mirrored gate's
command still appears verbatim in ci.yml. Nothing is retyped anywhere, including the runbook,
which is generated from this file and byte-diff gated the way docs/CONFIG.md already is.
"""
import argparse
import json
import os
import pathlib
import re
import shutil
import subprocess
import sys
import time

REPO = pathlib.Path(__file__).resolve().parent.parent
CI = REPO / ".github/workflows/ci.yml"
LOCAL_CI = REPO / "scripts/local-ci.sh"
RUNBOOK = REPO / "docs/release-runbook.md"

# Phases, in ceremony order. The order is a property of the release, not of this file's layout,
# and it is enforced: soak runs LAST of the pre-tag work because it is the most expensive and
# the most easily invalidated by a later commit, and the premortem and slop sweep run BEFORE it
# so a soak cycle is never spent proving a known-broken change.
PHASES = ["fast", "ci", "local", "pre-soak", "soak", "tag"]

# needs: preconditions the runner ENFORCES rather than trusts.
#   quiesced  - no daemon, no model server, no other soak; a 4h run must own the machine
#   host      - provisioned local host (embedder/model present); no CI mirror exists
#   version   - a --version X.Y.Z argument
#   operator  - a human must run it; the runner refuses and says so
GATES = [
    # ---- fast: seconds, run constantly -------------------------------------------------
    dict(id="vet", phase="fast", title="go vet",
         cmd="go vet ./...", ci=True, ci_job="lint"),
    dict(id="test-sleeps", phase="fast", title="flaky guard (no new test sleeps)",
         cmd="bash scripts/check-test-sleeps.sh", ci=True, ci_job="lint"),
    dict(id="lint", phase="fast", title="golangci-lint",
         cmd="golangci-lint run ./...", ci=True,
         ci_evidence="golangci/golangci-lint-action@ba0d7d2ec06a0ea1cb5fa41b2e4a3ab91d21278a",
         local_ci_evidence='bash "$self/golangci-pin.sh"',
         note="ci.yml runs this through golangci-lint-action, not as a raw command, so parity "
              "asserts the ACTION and its pinned commit (KOP-163) rather than the command string. Keep "
              "the local golangci-lint binary on the version ci.yml pins or the two disagree "
              "about what a lint error is.", ci_job="lint"),
    dict(id="architext", phase="fast", title="architext validate",
         cmd="architext validate .", ci=False,
         note="No CI mirror. The architecture data is read back to answer operator questions, "
              "so a false claim there reaches a human."),
    dict(id="soak-guards", phase="fast", title="soak-harness grading guards",
         cmd="bash scripts/run-soak-guards.sh", ci=True,
         note="Guards for the INSTRUMENT, not the product. They were invoked by nothing for "
              "weeks, which is how a KOP-189 (#437) grading defect was reported fixed while a sibling "
              "site kept it.", ci_job="lint"),

    # ---- ci: the real CI mirror --------------------------------------------------------
    # The unit-test gate mirrors ci.yml's SHARDED ubuntu leg: internal/db gets a dedicated
    # runner (~280 tests each replay all 87 migrations into a fresh store; the package consumed
    # 1707-1800s of a shared 30m budget and crossed it on runner variance, 2026-08-25), and the
    # remaining packages split round-robin across two more. Run locally, the two gates below
    # execute the same full surface sequentially.
    dict(id="test-db", phase="ci", title="unit tests: internal/db, race detector + coverage",
         cmd="go test -race -coverprofile=coverage.out -covermode=atomic -timeout 45m ./internal/db/...",
         ci=True,
         local_ci_evidence="go test -race -timeout 45m ./internal/db/...",
         note="-race is NOT optional. Running the plain form is what let a data race sit green "
              "locally while CI was red. The 45m ceiling is headroom for a cold build cache, "
              "not a budget to grow into.", ci_job="test", ci_step="Run unit tests with race detector and coverage (db shard)"),
    dict(id="test-rest", phase="ci", title="unit tests: everything except internal/db, race detector + coverage",
         cmd="go test -race -coverprofile=coverage.out -covermode=atomic -timeout 30m $(go list ./... | grep -v '^roboticus/internal/db' | sort)",
         ci=True,
         ci_evidence="go test -race -coverprofile=coverage.out -covermode=atomic -timeout 30m ${packages}",
         local_ci_evidence="go test -race -timeout 30m \\$(go list ./... | grep -v '^roboticus/internal/db')",
         note="CI computes the package list into $packages (round-robin across two shards); "
              "locally one invocation covers the same set.", ci_job="test", ci_step="Run unit tests with race detector and coverage (rest shard)"),
    dict(id="smoke", phase="ci", title="smoke test",
         cmd="go test -v -run '^TestSmoke_' -timeout 120s .", ci=True, ci_job="test-integration",
         local_ci_evidence="go test -run '^TestSmoke_' -timeout 120s ."),
    dict(id="architecture", phase="ci", title="architecture tests",
         cmd="go test -v -run TestArchitecture ./internal/api/", ci=True, ci_job="architecture",
         local_ci_evidence="go test -run TestArchitecture ./internal/api/"),
    dict(id="fuzz", phase="ci", title="fuzz crash gate (8 targets)",
         cmd="bash scripts/ci-fuzz.sh FuzzInjectionDetector_CheckInput ./internal/agent/ && "
             "bash scripts/ci-fuzz.sh FuzzInjectionDetector_Sanitize ./internal/agent/ && "
             "bash scripts/ci-fuzz.sh FuzzTelegramFormatter ./internal/channel/ && "
             "bash scripts/ci-fuzz.sh FuzzSignalFormatter ./internal/channel/ && "
             "bash scripts/ci-fuzz.sh FuzzWhatsAppFormatter ./internal/channel/ && "
             "bash scripts/ci-fuzz.sh FuzzValidateE164 ./internal/channel/ && "
             "bash scripts/ci-fuzz.sh FuzzIsValidCronExpression ./internal/schedule/ && "
             "bash scripts/ci-fuzz.sh FuzzMatchesCron ./internal/schedule/",
         ci=False,
         note="Each ci-fuzz.sh invocation is mirrored individually in ci.yml; the chain here is "
              "this runner's composition, so parity is asserted per target, not on this string."),
    dict(id="soak-fuzz", phase="ci", title="soak + longer fuzz window",
         cmd="bash scripts/run-soak-fuzz.sh", ci=True, ci_job="soak-fuzz"),
    dict(id="security", phase="ci", title="govulncheck",
         cmd="govulncheck ./...", ci=True, ci_job="security"),
    dict(id="build", phase="ci", title="static linux/amd64 build",
         cmd="just build-ci", ci=False,
         note="ci.yml builds via its own step; the justfile recipe is the local equivalent."),

    # ---- local: no CI mirror exists, and that is the point ------------------------------
    dict(id="slop-mechanical", phase="local", title="slop audit, mechanical half (FINAL)",
         cmd="go test . -run TestSlopAudit -count=1", ci=False,
         note="Runs LAST of the mechanical gates deliberately: it checks the release's own "
              "workmanship rather than the product. It cannot see a dead feature or a false "
              "claim; the slop sweep does that and does not substitute for it."),
    dict(id="embedder-reachability", phase="local", title="embedder reachability",
         cmd="go run . models embedder-check", ci=False,
         needs=["host"],
         note="Uses the configured embedder if it answers. With the bundled engine and nothing live, "
              "it uses a live sidecar if one turns up, else starts the provisioned one, validates real "
              "embeddings and stops it, so it passes with or without a daemon. Never downloads."),
    dict(id="embedder-soak", phase="local", title="embedder behavioral soak",
         cmd="bash scripts/run-embedder-soak.sh", ci=False, needs=["host"],
         note="Treats a SKIP as a FAILURE, so a degraded or absent embedder cannot pass "
              "silently. A bare `go test -tags soak` would skip to green. Runs the soaks under "
              "`roboticus models embedder-check --hold`: the live sidecar if there is one (a daemon's), "
              "else one it starts and stops, so it shares the instance embedder-reachability used."),

    # ---- pre-soak: ordered, and two are the operator's ----------------------------------
    dict(id="premortem", phase="pre-soak", title="ABORT premortem (frozen branch)",
         cmd=None, ci=False, needs=["agent"],
         runbook="operator-local: workflows/abort-premortem.js (untracked, see note)",
         note="NOT operator-only. It is an adversarial READ of the frozen tree: no host, no "
              "ports, no instance, no writes. It was marked OPERATOR-ONLY by copying that "
              "flag from slop-sweep, where it is real (`disable-model-invocation: true`), "
              "onto a gate where it is not -- so the runner refused a gate it had no reason "
              "to refuse.\n\n"
              "Five stations poll GO/NO-GO and their verdicts are recorded VERBATIM, never "
              "averaged.\n\n"
              "THE RUNBOOK IS NOT IN THIS REPOSITORY. The agent-workflow scaffolding that "
              "carried it was untracked on 2026-08-24, so a fresh clone has this gate's "
              "DEFINITION (the five stations, the verdict rule, the concurrency rule below) "
              "but not its automation. That is the accepted cost of keeping tool-specific "
              "scaffolding out of the repository. The gate is still runnable by hand from "
              "this description; what a clone loses is the ability to run it unattended. If "
              "that becomes a problem, the answer is to move the runbook into scripts/ under "
              "a tool-neutral name, not to re-commit the scaffolding directory.\n\n"
              "IT NEEDS NO HOST, so if a soak is ALREADY RUNNING, run this CONCURRENTLY -- do "
              "not kill the soak to restore the ordering. The ordering is a cost optimisation, "
              "not an invariant, and killing a running soak spends exactly the cycle the rule "
              "exists to protect. Done once, 2026-08-01: the kill also orphaned the daemon and "
              "its two llama-server sidecars, which respawned until the supervisor chain "
              "itself was killed."),
    # slop-sweep was HERE and is dropped from the v1.7.0 chain (operator decision,
    # 2026-08-01): the /slop-ferret skill is being replaced by a separate application, and a
    # gate must not block a release on a tool we are not using. The sweep DID run for v1.7.0
    # at bd8afdd6 -- verdict INCOMPLETE, two findings, both fixed -- so this release is not
    # unswept, it is un-gated. Restore a gate here when the replacement exists.
    #
    # NOTE the standing rule `pre-release-slop-audit` in docs/architext/data/rules.json still
    # mandates the sweep. That is deliberate and left for the maintainer: it is a protected
    # rule, and dropping a standing rule is a bigger decision than dropping it from one
    # release's chain. Flagged rather than silently reconciled.

    # ---- soak: owns the machine for ~4h -------------------------------------------------
    dict(id="soak", phase="soak", title="release behavioral soak suite (11 stages, ~4h)",
         cmd="uv run python scripts/run-release-soak-suite.py --report-dir {report_dir}",
         ci=False, needs=["quiesced", "host"],
         note="Compiles from the WORKING TREE at each stage, so the tree must not be touched "
              "for the duration. baseline-primary is ~2.6h and one scenario is ~50% of it: do "
              "NOT extrapolate an ETA from elapsed/completed while it is in flight."),

    # ---- tag: content gates release.yml enforces at tag time ----------------------------
    dict(id="changelog", phase="tag", title="CHANGELOG section for the version",
         cmd="grep -Fq '## [{version}]' CHANGELOG.md", ci=False, needs=["version"]),
    dict(id="release-notes", phase="tag", title="release notes embed the soak scorecard",
         cmd="grep -Fq '=== Release soak suite scorecard ===' docs/releases/v{version}-release-notes.md",
         ci=False, needs=["version"],
         note="Produced BY the soak, so it cannot be satisfied before one runs."),
    dict(id="soak-audit-heading", phase="tag", title="soak-suite audit refreshed to the version",
         cmd="grep -Fq 'v{version}' docs/testing/soak-suite-audit.md", ci=False, needs=["version"]),
    dict(id="release-truth-blockers", phase="tag", title="no open Release Truth blocker",
         cmd="uv run python scripts/release_gates.py --check-blockers --version {version}",
         ci=False, needs=["version"],
         note="release.yml refuses to tag past an open blocker. That is the gate working; "
              "waiving one is an operator decision, not a paperwork fix."),
    dict(id="release-notes-anchor", phase="tag",
         title="release-notes gate status describes the tree being tagged",
         cmd="uv run python scripts/release_gates.py --check-release-notes-anchor --version {version}",
         ci=False, needs=["version"],
         note="The notes are go:embed'd and served to operators as source-backed fact, so a stale "
              "gate claim is the agent lying about its own release. This block has now drifted "
              "twice; ccce9d68 fixed it as prose with no gate and it rotted again in five days. "
              "The gate asserts the anchor resolves, is an ancestor of HEAD, and that only "
              "documentation has changed since -- gate results may lag HEAD, never past a code "
              "change."),
]

BY_ID = {g["id"]: g for g in GATES}


def gates_for(phase):
    if phase == "all":
        return [g for p in PHASES for g in GATES if g["phase"] == p]
    return [g for g in GATES if g["phase"] == phase]


# --------------------------------------------------------------------------------------
# preconditions the runner ENFORCES

def host_is_quiesced():
    """A 4h soak must own the machine. Enumerate by exact process name, never a bare pattern:
    a `pkill -f` once matched the monitoring process too."""
    busy = []
    for name in ("roboticus", "llama-server", "ollama", "mlx_lm.server", "vllm"):
        r = subprocess.run(["pgrep", "-x", name], capture_output=True, text=True)
        if r.returncode == 0 and r.stdout.strip():
            busy.append(f"{name} (pids {r.stdout.split()})")
    r = subprocess.run(["pgrep", "-f", "run-release-soak-suite|run-agent-behavior-soak"],
                       capture_output=True, text=True)
    if r.returncode == 0 and r.stdout.strip():
        busy.append("another soak runner")
    return busy


def tree_is_clean():
    r = subprocess.run(["git", "-C", str(REPO), "status", "--porcelain"],
                       capture_output=True, text=True)
    return [l for l in r.stdout.splitlines() if l.strip()]


def unmet(gate, version, allow_dirty):
    """Every reason this gate must not run right now."""
    reasons = []
    needs = gate.get("needs", [])
    if "operator" in needs:
        reasons.append("OPERATOR-ONLY: a human must run this; the runner will not fake it")
    if "agent" in needs:
        reasons.append("AGENT-RUN: not a shell command. Run "
                       f"{gate.get('runbook', 'the workflow named in the runbook')} and record "
                       "its verdict. Not dangerous, not operator-only -- it is a read-only "
                       "review of the frozen tree and may run alongside a soak")
    if "version" in needs and not version:
        reasons.append("needs --version X.Y.Z")
    if "quiesced" in needs:
        busy = host_is_quiesced()
        if busy:
            reasons.append("host not quiesced: " + "; ".join(busy))
        dirty = tree_is_clean()
        if dirty and not allow_dirty:
            reasons.append(f"working tree has {len(dirty)} change(s); a soak compiles from the "
                           f"tree at each stage, so it must be frozen")
    if "host" in needs and not shutil.which("go"):
        reasons.append("needs a provisioned local host")
    return reasons


# --------------------------------------------------------------------------------------

def default_report_dir():
    """A soak with no --report-dir must still write somewhere findable, not to an empty string.
    `just gate soak` passes no report dir, so the unsubstituted form produced `--report-dir `
    and would have failed at launch -- a phantom command in the runner built to remove them."""
    return "tmp-soak-suite/" + time.strftime("%Y%m%d-%H%M%S")


def run_gate(gate, version, report_dir, dry, allow_dirty):
    reasons = unmet(gate, version, allow_dirty)
    if reasons:
        return dict(id=gate["id"], status="SKIPPED", seconds=0, reasons=reasons)
    rd = report_dir or (default_report_dir() if "{report_dir}" in (gate["cmd"] or "") else "")
    if rd:
        (REPO / rd).mkdir(parents=True, exist_ok=True)
    cmd = (gate["cmd"] or "").format(version=version or "", report_dir=rd)
    if dry:
        return dict(id=gate["id"], status="DRY", seconds=0, cmd=cmd)
    t0 = time.time()
    # No pipe. A pipe masks exit status, and `go build ... | head` once printed BUILD OK over a
    # failed build.
    r = subprocess.run(cmd, shell=True, cwd=REPO)
    return dict(id=gate["id"], status="PASS" if r.returncode == 0 else "FAIL",
                exit=r.returncode, seconds=round(time.time() - t0, 1), cmd=cmd)


def check_blockers(version=None):
    """Mirror release.yml's open-blocker gate. FAIL-CLOSED, like the thing it mirrors.

    The first version of this could not fail. It read
    `o.get("status") == "open" and "blocker" in json.dumps(o.get("kind","")).lower()` --
    and blocker records carry no `kind` field at all (they are id/title/severity/status/detail),
    nor does any `kind` value in any of the 41 release files contain "blocker". The predicate
    was unsatisfiable on this schema, so the gate always printed "no open Release Truth
    blockers" and returned 0. A gate that always passes, shipped inside the file written to
    eliminate that class.

    It was also fail-OPEN in shape: it asked "is this explicitly open?" where release.yml asks
    "is this NOT explicitly closed?". Those differ on every status the closed-set does not
    name -- `implementing`, `in-progress`, a typo, a missing field.

    And it swallowed everything: a bare `except Exception: continue` meant an unparseable
    Release Truth file produced the same reassuring sentence as a clean one. There was no
    recorded state distinguishing "examined and found none" from "could not look".
    """
    import glob
    # The closed vocabulary. "complete"/"completed" are synonyms of "closed" by operator
    # decision (2026-08-02): 13 blockers across v1.1.0 and v1.2.0 were written "complete",
    # which this gate read as OPEN. It never bit a tag, because the gate is scoped to the
    # release being tagged and v1.7.0's only such blocker is genuinely open, and it fails
    # in the safe direction (a false block, never a false pass). It was still wrong about
    # the data, and the dominant convention in Release Truth is the one it did not know.
    #
    # KEEP IN STEP WITH .github/workflows/release.yml -- TestReleaseGateClosedVocabulary
    # parses the jq IN(...) list there and fails if these two disagree. They were only ever
    # equal by coincidence before, which is what let this drift from the data unnoticed.
    CLOSED = {"verified-mitigated", "resolved", "closed", "fixed", "complete", "completed"}
    # SCOPED to the release being tagged, exactly as release.yml is
    # (detail="docs/architext/data/releases/v${ver//./-}.json"). Scanning every file instead
    # reports blockers from long-shipped releases and turns a real signal into noise the
    # reader learns to skip.
    if not version:
        print("gate: --version X.Y.Z is required; this mirrors release.yml, which scopes to "
              "the release being tagged", file=sys.stderr)
        return 2
    want = REPO / f"docs/architext/data/releases/v{version.replace('.', '-')}.json"
    if not want.is_file():
        print(f"gate: Release Truth detail {want.name} not found for v{version}; author it "
              f"before tagging", file=sys.stderr)
        return 1
    files = [str(want)]

    open_, unreadable = [], []
    for f in files:
        try:
            d = json.loads(pathlib.Path(f).read_text())
        except Exception as exc:
            # NOT swallowed. A file we cannot read is a blocker we cannot see.
            unreadable.append(f"{pathlib.Path(f).name}: {exc}")
            continue
        for b in d.get("blockers") or []:
            if not isinstance(b, dict):
                continue
            status = str(b.get("status") or "open").strip().lower()
            if status not in CLOSED:
                open_.append(f"{b.get('id', '?')} [{status}] in {pathlib.Path(f).name}")

    if unreadable:
        print("gate: Release Truth file(s) could not be parsed, so their blockers are UNKNOWN:\n  "
              + "\n  ".join(unreadable), file=sys.stderr)
        return 1
    if open_:
        print("gate: open Release Truth blocker(s):\n  " + "\n  ".join(sorted(set(open_)))
              + "\n\nrelease.yml refuses the tag on these. Close them with recorded evidence, "
                "or record the justified pull.", file=sys.stderr)
        return 1
    print(f"no open Release Truth blockers ({len(files)} file(s) examined)")
    return 0


def same_commit(a, b):
    """True when two (possibly abbreviated) SHAs name the same commit."""
    ra = subprocess.run(["git", "rev-parse", f"{a}^{{commit}}"], capture_output=True, text=True)
    rb = subprocess.run(["git", "rev-parse", f"{b}^{{commit}}"], capture_output=True, text=True)
    return ra.returncode == 0 and rb.returncode == 0 and ra.stdout.strip() == rb.stdout.strip()


def check_release_notes_anchor(version=None):
    """The release notes' gate-status claims must still describe the tree being tagged.

    WHY THIS GATE EXISTS. docs/releases/<version>-release-notes.md is go:embed'd into the binary
    and served to operators through search_kopos_product_knowledge as source-backed fact, so a
    stale claim there is not a documentation defect -- it is the agent giving a false answer about
    its own release. The v1.7.0 block twice drifted into exactly that: it claimed "Measured green
    at dd2d2f87" and "the soak suite is running and has not completed" while dozens of later
    commits, including blocker fixes, had superseded that commit and the soak had long since
    finished and produced findings. Commit ccce9d68 rewrote the same block to fix four false
    claims -- as prose, with no gate -- and it rotted again within five days. A prose fix with no
    gate is a fix with a shelf life.

    WHAT IT ASSERTS.
      1. The notes carry an explicit machine-checkable anchor: `<!-- gate-anchor: <sha> -->`.
         One line, owned by whoever ran the gates, instead of prose a reader must audit.
      2. Every commit SHA cited anywhere in the file RESOLVES as a git object. The block once
         cited three SHAs that resolve to nothing, so their claims could not be re-verified
         against any tree that exists -- unfalsifiable evidence is not evidence.
      3. The anchor is an ancestor of HEAD, and every commit between the anchor and HEAD touches
         ONLY documentation. That is the real invariant: gate results may lag HEAD, but only by
         commits that cannot invalidate them. A single change under internal/, cmd/ or main.go
         after the anchor means the measured tree is not the shipping tree, and the gates must be
         re-run and the anchor moved.
    """
    import glob
    if version:
        files = [f"docs/releases/v{version}-release-notes.md"]
    else:
        files = sorted(glob.glob("docs/releases/v*-release-notes.md"))
    if not files:
        print("gate: no release-notes file found to check", file=sys.stderr)
        return 1

    # Paths whose change cannot invalidate a build/test/soak measurement. Everything else can.
    # internal/productknowledge/embedded/ is here despite living under internal/: it is a
    # deterministic, byte-for-byte MIRROR of docs/, regenerated by scripts/gen-embedded-pack.sh and
    # held identical to its sources by a drift test. Without it this gate is unsatisfiable rather
    # than strict -- every release edits the notes, editing the notes regenerates the mirror, and
    # the anchor could then never name any commit but one that does not yet exist. The invariant
    # the gate actually defends is "no commit after the anchor can invalidate the measured
    # results", and a regenerated copy of documentation cannot. CHANGELOG.md is documentation in
    # the same sense as README: on 2026-10-07 a one-line release-date fix in it forced a full gate
    # rerun before the v1.7.0 tag.
    doc_only = (
        "docs/", "README", "CHANGELOG.md", "AGENTS.md", "CLAUDE.md", "ARCHITECTURE.md",
        "architecture_rules.md", "internal/productknowledge/embedded/",
    )

    def resolves(sha):
        return subprocess.run(["git", "cat-file", "-e", sha + "^{commit}"],
                              capture_output=True).returncode == 0

    failures = []
    for path in files:
        if not os.path.exists(path):
            failures.append(f"{path}: file does not exist")
            continue
        text = open(path, encoding="utf-8").read()

        anchors = re.findall(r"<!--\s*gate-anchor:\s*([0-9a-f]{7,40})\s*-->", text)
        if len(anchors) != 1:
            failures.append(
                f"{path}: expected exactly one `<!-- gate-anchor: <sha> -->` naming the commit the "
                f"gates were measured at, found {len(anchors)}")
            continue
        anchor = anchors[0]

        # Every SHA the file cites must resolve, or its claim cannot be re-verified.
        for sha in sorted(set(re.findall(r"`([0-9a-f]{7,40})`", text))):
            if not resolves(sha):
                failures.append(f"{path}: cites `{sha}`, which resolves to no git object")

        if not resolves(anchor):
            failures.append(f"{path}: gate-anchor {anchor} resolves to no git object")
            continue

        # The PROSE must name the anchor commit, not merely cite some resolvable SHA.
        # This gate previously checked only that every cited SHA existed and that the
        # anchor was a clean ancestor -- it never read the sentence that states the
        # result. So "Measured green at `9fcfc6c1`, the tip of this branch" shipped while
        # HEAD was 71 commits and 1756 Go files past it, and moving the anchor alone
        # would have turned the gate green with the false sentence still in place. That
        # line had already gone stale once before and been rewritten with a promise that
        # it could not; prose cannot keep that promise, so the two must agree by check.
        # This file is go:embed'd and served as source-backed fact, so the sentence IS
        # the answer an operator gets about whether the build was tested.
        measured = re.search(r"Measured green at\s+`([0-9a-f]{7,40})`", text)
        if not measured:
            failures.append(
                f"{path}: no 'Measured green at `<sha>`' claim found; the gate status must "
                f"state the commit it was measured at")
        elif not same_commit(measured.group(1), anchor):
            failures.append(
                f"{path}: gate status says measured at `{measured.group(1)}` but the "
                f"gate-anchor is {anchor}. The prose and the anchor must name the SAME "
                f"commit; re-run the gates at HEAD and update BOTH.")
        if subprocess.run(["git", "merge-base", "--is-ancestor", anchor, "HEAD"],
                          capture_output=True).returncode != 0:
            failures.append(f"{path}: gate-anchor {anchor} is not an ancestor of HEAD")
            continue

        changed = subprocess.run(["git", "diff", "--name-only", f"{anchor}..HEAD"],
                                 capture_output=True, text=True)
        if changed.returncode != 0:
            failures.append(f"{path}: could not diff {anchor}..HEAD")
            continue
        code_changes = [p for p in changed.stdout.split()
                        if p and not p.startswith(doc_only)]
        if code_changes:
            shown = "\n      ".join(code_changes[:10])
            more = f"\n      ... and {len(code_changes) - 10} more" if len(code_changes) > 10 else ""
            failures.append(
                f"{path}: gate results are anchored to {anchor}, but non-documentation changes "
                f"have landed since -- the measured tree is not the shipping tree:\n      "
                f"{shown}{more}\n    Re-run the gates at HEAD and move the anchor.")

    if failures:
        print("gate: release-notes gate status is not trustworthy:\n  - "
              + "\n  - ".join(failures), file=sys.stderr)
        return 1
    print(f"release-notes gate anchor(s) current ({len(files)} file(s) examined)")
    return 0


def parity():
    """Every CI-mirrored gate's command must appear VERBATIM in ci.yml.

    This is the check that would have caught the 2026-08-01 miss the day it was introduced,
    instead of a data race reaching a release candidate. It compares strings deliberately: a
    semantic comparison would need a YAML/shell model, and the failure mode here is a command
    that drifted by a flag, which string equality catches exactly.
    """
    ci = CI.read_text()

    # Scope each gate to the ci.yml JOB that runs it. Searching the whole file proves only
    # "this string exists somewhere", which is strictly weaker than the claim -- and it is not
    # theoretical: weakening the test gate to `go test -timeout 20m ./...` PASSED a whole-file
    # search, because that is verbatim the Windows non-race pass in the same workflow. The
    # ratchet was inert for the exact drift it was written to catch.
    def job_block(name):
        m = re.search(r"^  %s:\n(.*?)(?=^  [a-z][a-z-]*:\n|\Z)" % re.escape(name),
                      ci, re.S | re.M)
        return m.group(1) if m else None

    # And within a job, to the STEP. A job is still too coarse: ci.yml's `test` job runs three
    # variants -- linux with race+coverage, macOS with race, Windows WITHOUT race -- so a gate
    # claiming to mirror "the test job" matched the Windows form after -race was dropped from
    # it. That is the exact historical drift, passing the check written to catch it. Third
    # attempt at this assertion, and the first that fails the real mutation.
    def step_block(job_text, step_name):
        m = re.search(r"^      - name: %s\n(.*?)(?=^      - name: |\Z)" % re.escape(step_name),
                      job_text, re.S | re.M)
        return m.group(1) if m else None

    bad = []
    for g in GATES:
        if not g.get("ci"):
            continue
        want = g.get("ci_evidence", g["cmd"])
        job = g.get("ci_job")
        hay = job_block(job) if job else ci
        if hay is not None and g.get("ci_step"):
            hay = step_block(hay, g["ci_step"])
            if hay is None:
                bad.append((g["id"], f"ci.yml job {job!r} has no step named {g['ci_step']!r}"))
                continue
        if hay is None:
            bad.append((g["id"], f"ci.yml has no job named {job!r}"))
        elif want not in hay:
            bad.append((g["id"], f"not in ci.yml job {job!r}:\n  {want}"))
    for target, pkg in [("FuzzInjectionDetector_CheckInput", "./internal/agent/"),
                        ("FuzzMatchesCron", "./internal/schedule/")]:
        if f"bash scripts/ci-fuzz.sh {target} {pkg}" not in ci:
            bad.append(("fuzz", f"{target} {pkg}"))
    for gid, why in bad:
        print(f"PARITY FAIL {gid}: {why}", file=sys.stderr)
    if bad:
        print(f"\n{len(bad)} gate(s) drifted from CI. A gate weaker than CI is a gate that "
              f"always passes.", file=sys.stderr)
        return 1
    local_rc = parity_local()
    if local_rc != 0:
        return local_rc
    n = sum(1 for g in GATES if g.get("ci"))
    print(f"parity ok: {n} CI-mirrored gates match ci.yml and scripts/local-ci.sh verbatim")
    return 0


def parity_local():
    """Every CI-mirrored gate must also appear live (uncommented) in scripts/local-ci.sh.

    GitHub Actions is blocked on billing, so scripts/local-ci.sh is the gate that actually runs
    before merges (KOP-448). Checking only ci.yml lets local-ci.sh drift silently.
    """
    raw = LOCAL_CI.read_text()
    live = "\n".join(line for line in raw.splitlines() if not line.lstrip().startswith("#"))
    bad = []
    for g in GATES:
        if not g.get("ci"):
            continue
        want = g.get("local_ci_evidence", g["cmd"])
        if want not in live:
            bad.append((g["id"], f"not in scripts/local-ci.sh:\n  {want}"))
    if "bash scripts/ci-fuzz.sh" not in live:
        bad.append(("fuzz", "scripts/local-ci.sh no longer invokes bash scripts/ci-fuzz.sh"))
    for target, pkg in [("FuzzInjectionDetector_CheckInput", "./internal/agent/"),
                        ("FuzzMatchesCron", "./internal/schedule/")]:
        if f"{target} {pkg}" not in live:
            bad.append(("fuzz", f"{target} {pkg} missing from scripts/local-ci.sh"))
    for gid, why in bad:
        print(f"LOCAL-CI PARITY FAIL {gid}: {why}", file=sys.stderr)
    if bad:
        print(f"\n{len(bad)} gate(s) drifted from scripts/local-ci.sh.", file=sys.stderr)
        return 1
    n = sum(1 for g in GATES if g.get("ci"))
    print(f"local-ci parity ok: {n} CI-mirrored gates match scripts/local-ci.sh verbatim")
    return 0


def emit_runbook():
    """The runbook is GENERATED. Hand-copying it is how four sources came to disagree."""
    L = ["# Release runbook", "",
         "**Generated from `scripts/release_gates.py`. Do not edit by hand** — run",
         "`just gen-release-runbook`. A hand-maintained copy of a machine-readable truth drifts,",
         "and this project has the scars: the gates lived in four places with different subsets,",
         "and the disagreements were invisible until a data race reached a release candidate.", "",
         "Every gate below is individually runnable:", "", "```bash",
         "just gate <id>            # exactly one gate",
         "just gate-phase <phase>   # a phase, in ceremony order",
         "just gates                # list everything",
         "```", ""]
    for p in PHASES:
        gs = gates_for(p)
        if not gs:
            continue
        L += [f"## Phase `{p}`", ""]
        for g in gs:
            needs = g.get("needs", [])
            tags = []
            if g.get("ci"):
                tags.append("mirrors CI")
            if "operator" in needs:
                tags.append("**OPERATOR ONLY**")
            if "quiesced" in needs:
                tags.append("needs a quiesced host")
            if "host" in needs:
                tags.append("needs a provisioned host")
            if "version" in needs:
                tags.append("needs `--version`")
            L.append(f"### `{g['id']}` — {g['title']}")
            if tags:
                L.append(f"*{' · '.join(tags)}*")
            L.append("")
            L.append(f"```\n{g['cmd'] or '(no command: a human runs this)'}\n```")
            if g.get("note"):
                L.append("")
                L.append(g["note"])
            L.append("")
    RUNBOOK.write_text("\n".join(L).rstrip() + "\n")
    print(f"wrote {RUNBOOK.relative_to(REPO)} ({len(GATES)} gates)")
    return 0


def main():
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--list", action="store_true")
    ap.add_argument("--only")
    ap.add_argument("--phase")
    ap.add_argument("--version")
    ap.add_argument("--report-dir")
    ap.add_argument("--dry-run", action="store_true")
    ap.add_argument("--allow-skips", action="store_true",
                    help="exit 0 even when gates were skipped; a partial run, deliberately")
    ap.add_argument("--allow-dirty", action="store_true",
                    help="run tree-sensitive gates on a dirty tree; NEVER for a real soak")
    ap.add_argument("--parity", action="store_true")
    ap.add_argument("--parity-local", action="store_true")
    ap.add_argument("--emit-runbook", action="store_true")
    ap.add_argument("--check-blockers", action="store_true")
    ap.add_argument("--check-release-notes-anchor", action="store_true",
                    help="the release notes' gate-status claims must still describe the tree being "
                         "tagged (see check_release_notes_anchor)")
    a = ap.parse_args()

    if a.version and not re.fullmatch(r"\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?", a.version):
        print(f"--version {a.version!r} is not a semver; refusing to interpolate it into a "
              f"shell command", file=sys.stderr)
        return 2
    if a.report_dir and not re.fullmatch(r"[A-Za-z0-9._/-]+", a.report_dir):
        print(f"--report-dir {a.report_dir!r} has shell-unsafe characters; refusing",
              file=sys.stderr)
        return 2

    if a.check_blockers:
        return check_blockers(a.version)
    if a.check_release_notes_anchor:
        return check_release_notes_anchor(a.version)
    if a.parity:
        return parity()
    if a.parity_local:
        return parity_local()
    if a.emit_runbook:
        return emit_runbook()

    if a.list:
        print(f"{'ID':26} {'PHASE':9} {'CI':4} TITLE")
        for g in GATES:
            flag = "yes" if g.get("ci") else "-"
            if "operator" in g.get("needs", []):
                flag = "OP"
            print(f"{g['id']:26} {g['phase']:9} {flag:4} {g['title']}")
        return 0

    if a.only:
        if a.only not in BY_ID:
            print(f"unknown gate {a.only!r}; --list to see them", file=sys.stderr)
            return 2
        todo = [BY_ID[a.only]]
    elif a.phase:
        todo = gates_for(a.phase)
        if not todo:
            print(f"unknown phase {a.phase!r}; one of {PHASES + ['all']}", file=sys.stderr)
            return 2
    else:
        ap.print_help()
        return 2

    results = []
    for g in todo:
        print(f"\n=== {g['id']}: {g['title']}")
        res = run_gate(g, a.version, a.report_dir, a.dry_run, a.allow_dirty)
        results.append(res)
        for r in res.get("reasons", []):
            print(f"    SKIPPED: {r}")
        if res["status"] == "FAIL":
            print(f"    FAILED (exit {res['exit']}) after {res['seconds']}s")
            break

    print(f"\n{'GATE':26} RESULT")
    for r in results:
        extra = f" ({r['seconds']}s)" if r.get("seconds") else ""
        print(f"{r['id']:26} {r['status']}{extra}")
    failed = [r for r in results if r["status"] == "FAIL"]
    skipped = [r for r in results if r["status"] == "SKIPPED"]
    if skipped:
        print(f"\n{len(skipped)} gate(s) SKIPPED and NOT verified — a skip is not a pass.")
    if failed:
        return 1
    # A skipped gate did not run, so this invocation cannot report success. It used to
    # print the line above and then `return 0`, so the message and the exit code
    # disagreed and every automated caller believed the phase had passed -- including
    # all five tag-phase gates, which skip without --version and were therefore
    # unrunnable and green at the same time. Exit 2 (INCOMPLETE) so a caller can tell
    # "verified" from "not run", and neither reads as success. Pass --allow-skips when
    # a partial run is what you meant.
    if skipped and not a.allow_skips:
        print("exit 2: INCOMPLETE — rerun with the missing inputs, or pass --allow-skips if a partial run was intended.")
        return 2
    return 0


if __name__ == "__main__":
    sys.exit(main())
