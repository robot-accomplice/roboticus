#!/usr/bin/env python3
"""Release behavioral-soak orchestration harness (WS-SOAK / v1.3.0).

One command that runs the FULL release behavioral soak suite the way
docs/testing/release-procedure.md prescribes: serialize every runner (one at a
time -- the host cannot run them concurrently without contention skewing
latency/timeout results), route the behavior runners onto the cloud strong model
(a cloud strong model) per the release-evidence rule, GATE ON RESOLUTION (every runner must
pass; a severity tier is never a license to ship a failure), and emit one unified
scorecard plus per-runner logs.

This replaces the hand-run sequence of six separate scripts with a single,
serialized, gated, scorecarded entrypoint. The runner registry is extensible: the
answer-fidelity correct-answer-survival inverse-soak registers here as another
SoakRunner once it lands (its `gate_on_resolution` flag is already honored).

Safety: behavioral runners self-manage an isolated server (ManagedServer); this
harness never targets production (~/.kopos). Pass --instance to override the
dev/test instance the child runners use.

Usage:
  scripts/run-release-soak-suite.py                # run the whole suite, gated
  scripts/run-release-soak-suite.py --dry-run      # print the serialized plan
  scripts/run-release-soak-suite.py --only battery # run a single runner by name
"""

from __future__ import annotations

import argparse
import dataclasses
import json
import os
import re
import subprocess
import sys
import threading
import time
import tomllib
from typing import Dict, List, Optional

REPO_ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
SCRIPTS = os.path.join(REPO_ROOT, "scripts")

# Cloud strong-model route: the canonical release behavioral evidence
# (release-procedure.md, corrected 2026-06-16). Applied to the live behavior
# runners; the embedder/fuzz runners manage their own model/env.
# Match the PRODUCTION primary (~/.kopos: deepseek/deepseek-v4-flash). The
# soak previously hardcoded deepseek-v4-pro (the slow reasoning variant), which (a)
# did not validate the model production actually serves and (b) took 29-33s on the
# v1.3.0 web/multi-step scenarios, exceeding the 30s per_provider_timeout and
# producing canned provider-fallback failures. Flash is the production model and
# fits the deadline.
# The cloud strong-model route for the stages whose subject is FRAMEWORK behaviour rather than the
# local stack. Which provider serves it is a credit/availability decision, not a property of what
# these stages measure, so it is config-driven (SOAK_CLOUD_MODEL) instead of a literal -- a literal
# here is how the suite would keep naming a provider it no longer routes to.
#
# Default deepseek/deepseek-v4-flash, on the standing rule that every soak takes the FASTEST
# RELIABLY PERFORMING model in each lane. The model is not what these stages test: measured on the
# 2026-08-18 battery, 97.6% of latency was MODEL time and 2.1% was framework, so the cloud model
# choice sets the suite's wall-clock and almost nothing else.
#
# MEASURED, same 38/38 battery scenarios: deepseek-v4-flash 1224s vs moonshot/kimi-k2.5 3098s --
# 2.5x. deepseek-v4-flash is also the route of the last recorded complete-suite run, so its
# reliability at this workload is evidenced rather than assumed.
#
# Rejected, and why, so this is not re-litigated: kimi-k2-turbo-preview is faster still but FAILED
# a scenario (2026-08-14) -- "reliably performing" is the binding half of the rule and speed never
# buys past it; kimi-k3 is heavily rate limited, slow, and burns tokens (operator). kimi-k2.5 is
# clean but 2.5x slower, and remains the fallback when deepseek credit is exhausted.
#
# FUNDING IS A PRECONDITION, not a tiebreak: a lane that runs dry mid-suite costs far more time
# than the faster model saved. Check the balance before a long run, not after it fails.
CLOUD_MODEL = os.environ.get("SOAK_CLOUD_MODEL", "").strip() or "deepseek/deepseek-v4-flash"
CLOUD_ENV = {
    "SOAK_ALLOW_NONLOCAL_MODEL": "1",
    "SOAK_LOCAL_MODEL": CLOUD_MODEL,
}

# The seed baseline's OWN configured primary, with no model override at all. This is the
# HARD v1.7.0 release gate (operator decision 2026-07-23): KOP-93 (#326) closes only when BOTH the
# cloud battery AND a run of the canonical seed baseline under its own primary are green.
#
# WHY THE BATTERY CANNOT SUPPLY IT: run-agent-behavior-soak.py applies SOAK_LOCAL_MODEL
# whenever it is set, REGARDLESS of SOAK_BASELINE. So the battery -- which always carries
# CLOUD_ENV -- proves the seed CONFIG, paths and credentials are the base, and never
# that testdata/soak/baseline.toml's primary ran a single turn.
#
# WHY THE KEYS ARE SET TO EMPTY RATHER THAN OMITTED: each runner's env is layered over
# dict(os.environ), so an env={} runner INHERITS a SOAK_LOCAL_MODEL exported in the
# operator's shell. Omitting the key would leave this gate silently overridable from the
# outside -- the same "configured on, functionally inert" shape it exists to close. The
# soak script strips and treats empty as unset, so an explicit "" is a real clear.
SEED_BASELINE_ENV = {
    "SOAK_BASELINE": "seed",
    "SOAK_LOCAL_MODEL": "",
    "SOAK_ALLOW_NONLOCAL_MODEL": "0",
}
# SOAK_BASELINE_FIRST: scenarios baseline-primary runs first (same set; see SOAK_SCENARIOS_FIRST in
# run-agent-behavior-soak.py). Passed to that runner only: battery runs the same script on another
# route and keeps its own order.
if os.environ.get("SOAK_BASELINE_FIRST", "").strip():
    SEED_BASELINE_ENV["SOAK_SCENARIOS_FIRST"] = os.environ["SOAK_BASELINE_FIRST"].strip()


# LANES. A stage's lane is the resource it CONTENDS FOR, and it is what decides which stages may
# run at the same time.
#
# The suite used to serialize everything, which made its wall-clock the SUM of stages that mostly
# do not compete. Measured on the 2026-08-18 battery: 97.6% of a cloud stage's latency is time spent
# waiting on a remote model and only 2.1% is framework CPU. Meanwhile baseline-primary pins 7 of 10
# local threads and was 80.6% of a recorded 5h24m suite. Running a network-bound stage after a
# compute-bound one, rather than beside it, spends an hour of wall-clock buying nothing.
#
# LANE_LOCAL stages compete for CPU/GPU and MUST stay serialized with each other: the bundled chat
# host, the embedder sidecar and the native fuzzer all want the same cores, and overlapping them
# would measure contention rather than behaviour.
#
# LANE_CLOUD stages are network-bound. They serialize within their own lane -- one provider, one
# rate limit, and a cheap way to keep provider-side pressure comparable to a serial run -- but run
# CONCURRENTLY with the local lane.
LANE_LOCAL = "local"
LANE_CLOUD = "cloud"

# One base port per concurrent lane. A stage's daemon binds this port and derives its sidecars from
# it (+1000 embedder, +1001 chat host), so lanes must be spaced wider than that to stay disjoint.
# The local lane keeps the historical default so previously recorded local timings stay comparable.
LANE_BASE_PORTS = {LANE_LOCAL: 18790, LANE_CLOUD: 18890}


@dataclasses.dataclass(frozen=True)
class SoakRunner:
    name: str  # short stable handle (used by --only)
    title: str  # human description
    argv: List[str]  # command, relative paths resolved against scripts/
    env: Dict[str, str]  # extra env (routing) layered over the parent env
    gate_on_resolution: bool = True  # any failure fails the suite -- no tier excuse
    lane: str = LANE_LOCAL  # which resource this stage contends for; see LANE_* above


# The full release suite, in serialized execution order. Order matters: the
# embedder gate runs first (a lost embedder invalidates everything downstream),
# the primary battery second (its scorecard is the release artifact), then the
# remaining behavior runners, then the deterministic fuzz/soak loop.
SUITE: List[SoakRunner] = [
    SoakRunner(
        name="embedder",
        title="Embedder-dependent guards on the bundled nomic embedder (the live sidecar, else one started for the run; no Ollama; n-gram floor is the failure floor; SKIP=FAIL)",
        argv=["bash", os.path.join(SCRIPTS, "run-embedder-soak.sh")],
        env={},
    ),
    SoakRunner(
        name="local-chat-host",
        title="Bundled chat host serves generation locally end-to-end (sustained + burst; every turn via bundled-llama.cpp, no Ollama/cloud)",
        argv=["bash", os.path.join(SCRIPTS, "run-local-sidecar-soak.sh")],
        # Local-only: builds its own binary, isolated instance, no cloud route. The
        # route verdict (non-local-route=0) is the gate. Both this and the embedder
        # runner are bundled-only (no Ollama); the suite has no Ollama dependency.
        env={},
    ),
    SoakRunner(
        name="battery",
        title="Primary live behavior battery (cloud strong model) -- precondition-10 scorecard artifact",
        argv=["python3", os.path.join(SCRIPTS, "run-agent-behavior-soak.py")],
        env=CLOUD_ENV,
        lane=LANE_CLOUD,
    ),
    SoakRunner(
        # HARD v1.7.0 gate. Deliberately NOT CLOUD_ENV: this is the only stage that
        # measures the shipping local primary the seed baseline declares, so an override
        # here would make the gate unfalsifiable.
        name="baseline-primary",
        title="Canonical seed baseline under its OWN configured primary (no SOAK_LOCAL_MODEL override; bundled local host) -- hard v1.7.0 gate for KOP-93 (#326)",
        argv=["python3", os.path.join(SCRIPTS, "run-agent-behavior-soak.py")],
        env=SEED_BASELINE_ENV,
    ),
    SoakRunner(
        name="adversarial",
        title="Adversarial regression over tier:live registry cases (cloud strong model)",
        argv=["python3", os.path.join(SCRIPTS, "run-adversarial-soak.py")],
        env=CLOUD_ENV,
        lane=LANE_CLOUD,
    ),
    SoakRunner(
        name="memory-grounding",
        title="Memory grounding / recall behavior (cloud strong model)",
        argv=["python3", os.path.join(SCRIPTS, "run-memory-grounding-soak.py")],
        env=CLOUD_ENV,
        lane=LANE_CLOUD,
    ),
    SoakRunner(
        name="prompt-compression",
        title="Prompt-compression behavior under load (cloud strong model)",
        argv=["python3", os.path.join(SCRIPTS, "run-prompt-compression-soak.py")],
        env=CLOUD_ENV,
        lane=LANE_CLOUD,
    ),
    SoakRunner(
        name="soak-fuzz",
        title="Deterministic soak loop + bounded native fuzz on security-critical inputs",
        argv=["bash", os.path.join(SCRIPTS, "run-soak-fuzz.sh")],
        env={"SOAK_ROUNDS": "2", "FUZZ_SECONDS": "20"},
    ),
    SoakRunner(
        name="answer-fidelity",
        title="Answer-fidelity inverse soak (correct-answer survival through persist/guard/finalize/compaction; deterministic, no model; SKIP=FAIL)",
        argv=["bash", os.path.join(SCRIPTS, "run-answer-fidelity-soak.sh")],
        env={},
        lane=LANE_CLOUD,
    ),
    SoakRunner(
        name="answer-fidelity-live",
        title="Answer-fidelity LIVE-integration inverse soak (curated correct answers end-to-end through the clone; cloud strong model)",
        argv=["python3", os.path.join(SCRIPTS, "run-answer-fidelity-live-soak.py")],
        env=CLOUD_ENV,
        lane=LANE_CLOUD,
    ),
    SoakRunner(
        # LOCAL-primary (bundled chat host), NOT the cloud route: LittleLamb is the tool-decision
        # path only on a local primary, so this runner forces the local route itself.
        # Discharges the LittleLamb default-on GO-WITH-CONDITIONS obligation: v1.3.9
        # repeat-back correct-answer survival + published DIRECT_ANSWER:forced ratio + router latency.
        name="littlelamb-ratio",
        title="LittleLamb default-on obligation soak (v1.3.9 repeat-back survival + DIRECT_ANSWER:forced ratio + router latency; local-primary bundled chat host)",
        argv=["python3", os.path.join(SCRIPTS, "run-littlelamb-ratio-soak.py")],
        env={},
    ),
]


def resolve_instance_dir(instance: str) -> str:
    """The instance whose config the local-primary runners actually route through."""
    return os.path.expanduser(instance or os.environ.get(
        "SOAK_SOURCE_ROOT", os.path.join(os.path.expanduser("~"), ".kopos-dev")))


def config_model_identity(cfg_path: str, instance_dir: str = "") -> Dict[str, str]:
    """Read the model identity a given config declares.

    A scorecard that records only pass/fail cannot be attributed to anything: the
    same battery is green on a 30B MoE and on a 1.5B floor, and six months later
    nothing says which one produced the numbers. The configured primary and the
    pinned GGUF are what make a stored result comparable to the next one.
    """
    identity = {"instance_dir": instance_dir, "config_path": cfg_path}
    try:
        with open(cfg_path, "rb") as f:
            cfg = tomllib.load(f)
    except (OSError, tomllib.TOMLDecodeError) as exc:
        # Recorded rather than raised: an unreadable config must not abort a soak,
        # but a silently absent model identity is the defect this exists to end.
        identity["error"] = f"could not read model identity: {exc}"
        return identity
    models = cfg.get("models", {}) or {}
    identity["configured_primary"] = str(models.get("primary", "") or "")
    identity["configured_fallbacks"] = ", ".join(models.get("fallbacks", []) or [])
    gguf = (models.get("local_chat_host", {}) or {}).get("gguf", {}) or {}
    identity["pinned_gguf"] = str(gguf.get("file", "") or "")
    identity["pinned_gguf_sha256"] = str(gguf.get("sha256", "") or "")
    return identity


def instance_model_identity(instance_dir: str) -> Dict[str, str]:
    """The model identity of the live dev/test INSTANCE config."""
    return config_model_identity(os.path.join(instance_dir, "kopos.toml"), instance_dir)


def seed_baseline_model_identity() -> Dict[str, str]:
    """The model identity the CANONICAL SEED baseline declares.

    Seed-baseline runners copy testdata/soak/baseline.toml over the isolated config, so the
    instance's primary is NOT what serves their turns. Reporting the instance identity for
    them would name the wrong model on the one row whose whole purpose is to prove which
    model ran -- and per the note on runner_model_route, a field that names the wrong model
    is worse than an empty one, because it will be believed.
    """
    return config_model_identity(os.path.join(REPO_ROOT, "testdata", "soak", "baseline.toml"))


def runner_model_route(r: "SoakRunner") -> str:
    """What THIS runner's row can honestly claim about its model.

    An explicit SOAK_LOCAL_MODEL is the model, full stop. Everything else is
    recorded as "instance-default" rather than being filled in from the configured
    primary: several runners force the LOCAL route themselves (littlelamb needs a
    local primary for the tool-decision path), so copying the primary in would
    stamp deepseek onto rows that never touched it. A field that says
    "instance-default" is honest and points at the suite-level identity; a field
    that names the wrong model is worse than an empty one, because it will be
    believed.
    """
    override = r.env.get("SOAK_LOCAL_MODEL") or ""
    if override:
        return override
    # A runner that pins the seed baseline AND clears the override is served by the
    # baseline's own configured primary, which is a KNOWN model, not "whatever the
    # instance says". Naming it is the entire point of the hard v1.7.0 gate: a green row
    # that cannot say which model produced it is what let the override go unnoticed.
    if r.env.get("SOAK_BASELINE") == "seed":
        seed_primary = seed_baseline_model_identity().get("configured_primary") or ""
        if seed_primary:
            return f"seed-baseline:{seed_primary}"
    return "instance-default"


def parse_args(argv: Optional[List[str]] = None) -> argparse.Namespace:
    p = argparse.ArgumentParser(description="Release behavioral-soak orchestration harness")
    p.add_argument("--dry-run", action="store_true", help="print the execution plan; run nothing")
    p.add_argument("--serial", action="store_true",
                   help="run EVERY stage in one lane (whole-suite serialization, the pre-lane "
                        "behaviour). Use to establish whether a failure depends on concurrency.")
    p.add_argument("--only", default="", help="run a single runner by name (see --dry-run)")
    p.add_argument("--skip", default="", help="comma-separated runner names to omit; the omission is "
                                              "RECORDED and the run is reported as INCOMPLETE, never green")
    p.add_argument("--instance", default=os.environ.get("KOPOS_SOAK_INSTANCE", ""),
                   help="dev/test instance dir for child runners (never production)")
    p.add_argument("--report-dir", default="", help="where to write logs + unified scorecard")
    p.add_argument("--resume-from", default="",
                   help="prior report-dir whose PASS results at the exact same clean git SHA "
                        "may be carried forward; mismatches or dirty trees fail closed to a full run")
    return p.parse_args(argv)


def git_substrate(repo_root: str = REPO_ROOT) -> Dict[str, object]:
    """Return the exact git SHA and dirty-tree flag for repo_root.

    Fails closed (empty SHA, dirty=True) when git cannot be queried so a run
    with unknown code identity can never carry forward cached stage results.
    """
    try:
        sha = subprocess.check_output(
            ["git", "-C", repo_root, "rev-parse", "HEAD"],
            text=True,
            stderr=subprocess.DEVNULL,
            timeout=10,
        ).strip()
        status = subprocess.check_output(
            ["git", "-C", repo_root, "status", "--porcelain"],
            text=True,
            stderr=subprocess.DEVNULL,
            timeout=10,
        ).strip()
    except Exception:
        return {"git_sha": "", "git_dirty": True}
    return {"git_sha": sha, "git_dirty": bool(status)}


def load_resumable_passes(
    resume_dir: str,
    current_substrate: Dict[str, object],
) -> tuple[Dict[str, Dict[str, object]], str]:
    """Load prior PASS rows eligible for carry-forward from resume_dir.

    Fails closed on any ambiguity: unreadable or malformed scorecard, dirty
    current tree, dirty prior tree, or SHA mismatch all return an empty dict
    plus a human-readable reason so the suite runs cleanly from scratch.
    """
    if not resume_dir:
        return {}, ""
    cur_sha = str(current_substrate.get("git_sha") or "").strip()
    cur_dirty = bool(current_substrate.get("git_dirty", True))
    if not cur_sha or cur_dirty:
        return {}, "current working tree is dirty or has unknown git SHA; refusing resume (full run)"

    scorecard_path = os.path.join(os.path.expanduser(resume_dir), "scorecard.json")
    try:
        with open(scorecard_path, "r", encoding="utf-8") as f:
            prior = json.load(f)
    except (OSError, json.JSONDecodeError) as exc:
        return {}, f"could not read prior scorecard at {scorecard_path}: {exc}; refusing resume (full run)"

    if not isinstance(prior, dict):
        return {}, f"malformed prior scorecard at {scorecard_path}; refusing resume (full run)"

    prior_sub = prior.get("substrate")
    if not isinstance(prior_sub, dict):
        return {}, f"prior scorecard at {scorecard_path} lacks substrate metadata; refusing resume (full run)"

    prior_sha = str(prior_sub.get("git_sha") or "").strip()
    prior_dirty = bool(prior_sub.get("git_dirty", True))
    if prior_dirty or not prior_sha:
        return {}, f"prior run at {resume_dir} was from a dirty or unknown tree; refusing resume (full run)"
    if prior_sha != cur_sha:
        return {}, (
            f"substrate SHA mismatch (prior={prior_sha[:12]}, current={cur_sha[:12]}); "
            "refusing resume (full run)"
        )

    carried: Dict[str, Dict[str, object]] = {}
    for row in prior.get("runners") or []:
        if not isinstance(row, dict):
            continue
        name = str(row.get("name") or "").strip()
        if not name or row.get("passed") is not True:
            continue
        cloned = dict(row)
        cloned["execution"] = "carried_forward"
        cloned["carried_forward_from"] = resume_dir
        carried[name] = cloned
    return carried, ""


def selected_runners(only: str, skip: str = "") -> List[SoakRunner]:
    """Resolve the runners to execute.

    --skip exists so that omitting a stage is a RECORDED act. The alternative in use was
    naming ten runners to --only, which produces a scorecard indistinguishable from a
    complete suite: the same "all N runners passed" line, with the eleventh simply absent.
    A stage that did not run is not a stage that passed, and the report has to say so.
    """
    chosen = SUITE
    if only:
        wanted = [n.strip() for n in only.split(",") if n.strip()]
        chosen = [r for r in SUITE if r.name in wanted]
        if not chosen:
            names = ", ".join(r.name for r in SUITE)
            raise SystemExit(f"unknown runner(s) {only!r}; known runners: {names}")
    if skip:
        unwanted = [n.strip() for n in skip.split(",") if n.strip()]
        known = {r.name for r in SUITE}
        unknown = [n for n in unwanted if n not in known]
        if unknown:
            names = ", ".join(r.name for r in SUITE)
            raise SystemExit(f"unknown runner(s) to skip {unknown!r}; known runners: {names}")
        chosen = [r for r in chosen if r.name not in unwanted]
        if not chosen:
            raise SystemExit(f"--skip {skip!r} removed every runner; nothing to run")
    return chosen


def skipped_runner_names(runners: List[SoakRunner]) -> List[str]:
    """Which suite stages are NOT in this run. Derived from the suite, so a stage added
    later and then skipped is still reported rather than silently missing."""
    running = {r.name for r in runners}
    return [r.name for r in SUITE if r.name not in running]


def run_one(runner: SoakRunner, env: Dict[str, str], log_path: str) -> Dict[str, object]:
    """Run a single runner serialized, tee output to log_path, return its result."""
    started = time.time()
    with open(log_path, "wb") as log:
        proc = subprocess.run(runner.argv, cwd=REPO_ROOT, env=env,
                              stdout=log, stderr=subprocess.STDOUT)
    return {
        "name": runner.name,
        "title": runner.title,
        "argv": runner.argv,
        "exit_code": proc.returncode,
        "passed": proc.returncode == 0,
        "gate_on_resolution": runner.gate_on_resolution,
        "duration_s": round(time.time() - started, 1),
        "log": log_path,
    }


def gate(results: List[Dict[str, object]]) -> List[str]:
    """Gate on RESOLUTION: any gated runner that did not pass fails the suite.
    A severity tier is never a license to ship -- there is no tier-based excuse
    path here. Returns the list of failing runner names (empty == suite green)."""
    return [str(r["name"]) for r in results
            if r.get("gate_on_resolution") and not r.get("passed")]


def print_plan(
    runners: List[SoakRunner],
    instance: str,
    serial: bool = False,
    carried: Optional[Dict[str, Dict[str, object]]] = None,
    resume_note: str = "",
) -> None:
    carried = carried or {}
    lanes: Dict[str, List[SoakRunner]] = {}
    for r in runners:
        if r.name in carried:
            continue
        lanes.setdefault(r.lane, []).append(r)
    print("Release behavioral-soak suite -- execution plan:")
    if resume_note:
        print(f"  resume: {resume_note}")
    elif carried:
        print(f"  resume: carrying forward {len(carried)} passed stage(s) at matching clean SHA")
    if serial:
        # The plan must describe what will ACTUALLY run. Advertising lanes under --serial would
        # misreport the execution model, and a plan that misdescribes the run is worse than none.
        print("  --serial: every stage runs in ONE lane (whole-suite serialization)")
    elif len(lanes) > 1:
        print("  lanes run CONCURRENTLY; stages within a lane run serially:")
        for lane, rs in lanes.items():
            print(f"    {lane:<6} (port {LANE_BASE_PORTS.get(lane, '-')}): {', '.join(r.name for r in rs)}")
    print(f"  instance: {instance or '(child runner default; dev/test, never production)'}")
    for i, r in enumerate(runners, 1):
        if r.name in carried:
            src = carried[r.name].get("carried_forward_from", "")
            print(f"  [{i}/{len(runners)}] {r.name:<18} [CARRY FORWARD from {src}] {r.title}")
            continue
        route = ",".join(f"{k}={v}" for k, v in r.env.items()) or "(runner default)"
        print(f"  [{i}/{len(runners)}] {r.name:<18} [RUN] {r.title}")
        print(f"        route: {route}")
    omitted = skipped_runner_names(runners)
    if omitted:
        print(f"  OMITTED ({len(omitted)}): {', '.join(omitted)}")
        print("  this run is INCOMPLETE and is not a release gate; the omitted stages stay owed")
    print("  gate: every runner must pass (gate-on-resolution; no severity-tier excuse)")


def host_load_per_cpu() -> float:
    """1-minute load average per CPU. > ~1.0 means the host is oversubscribed."""
    return os.getloadavg()[0] / (os.cpu_count() or 1)


def preflight_load_gate(load_per_cpu: float, threshold: float) -> Optional[str]:
    """Abort reason if the host is too loaded for a VALID soak, else None.

    A thrashing host forces provider timeouts -> silent fallback to the weak
    bundled model, which invalidates the behavioral measurement AND burns paid
    cloud credit over ~90 minutes before anyone notices (observed 2026-06-23:
    load 9.7/cpu from leaked busy-loops -> 11/13 battery failures were served by
    the weak fallback, not the configured model). Catch it before the first
    model call rather than RCA'ing the contamination afterward."""
    if load_per_cpu > threshold:
        return (
            f"host load {load_per_cpu:.1f}/cpu exceeds the {threshold:.1f}/cpu ceiling; "
            "a thrashing host forces provider timeouts and silent weak-model fallback, "
            "invalidating the soak and burning cloud credit. Quiesce the host (check for "
            "runaway processes) or override with SOAK_MAX_LOAD_PER_CPU=<n>."
        )
    return None


def host_memory_free_pct() -> Optional[float]:
    """The OS's OWN system-wide free-memory percentage, or None if unreadable.

    Deliberately not vm.swapusage: that counter is STICKY on macOS. It reports pages ever
    swapped, not current pressure, so a host that thrashed an hour ago still reads ~96% used
    when it is completely healthy -- measured here at 96.6% used while the host had 7.8GB free
    and zero paging. A gate on that number fires on healthy hosts, and a gate that cries wolf
    gets overridden by habit, which is worse than no gate.
    """
    try:
        out = subprocess.check_output(["memory_pressure", "-Q"], text=True, timeout=10)
    except Exception:
        return None
    m = re.search(r"free percentage:\s*(\d+)", out)
    return float(m.group(1)) if m else None


def host_swapout_rate(sample_seconds: float = 2.0) -> Optional[float]:
    """Pages swapped OUT per second, sampled over a short window, or None if unreadable.

    This is the pathology itself rather than a proxy for it: sustained paging during a soak
    means the local model's weights are being evicted and re-faulted between requests. It is a
    RATE, so unlike a swap-usage level it reflects what is happening now.
    """
    def counter() -> Optional[int]:
        try:
            out = subprocess.check_output(["vm_stat"], text=True, timeout=10)
        except Exception:
            return None
        m = re.search(r"Swapouts:\s*(\d+)", out)
        return int(m.group(1)) if m else None

    first = counter()
    if first is None:
        return None
    time.sleep(sample_seconds)
    second = counter()
    if second is None:
        return None
    return max(0.0, (second - first) / sample_seconds)


def preflight_memory_gate(free_pct: Optional[float], swapout_rate: Optional[float],
                          min_free_pct: float, max_swapout_rate: float) -> Optional[str]:
    """Abort reason if the host is memory-thrashing, else None.

    THE GAP THIS CLOSES: preflight_load_gate measures CPU only. On 2026-07-30 the seed-baseline
    stage ran on a host with 0.06GB free, 12.5GB compressed and 20.4M cumulative swapouts. The
    local 8B's weights were evicted between requests -- its RSS collapsed from 8.27GB to 0.27GB
    -- so each turn took ~300s instead of seconds. A 38-scenario stage was on track to run for
    hours measuring the swap subsystem instead of the model. CPU load was 1.6/cpu, well under
    the ceiling, so the existing gate passed it.

    A local-primary soak loads multi-GB weights and is therefore far more sensitive to memory
    than to CPU, which means the stage the operator made a HARD release gate is precisely the
    one CPU load cannot protect.

    Thresholds are deliberately CONSERVATIVE, and the reference readings are recorded so a
    future reader can retune them against evidence rather than taste: a healthy quiesced host
    measured 80% free and 0 swapouts/s here, while the DeepSeek battery passed with as little as
    13.85% of memory available. The gate must catch thrash without failing a tight-but-working
    run, so it fires on sustained paging or on a genuinely starved host, not on tightness alone.
    """
    if free_pct is None or swapout_rate is None:
        return (
            "could not read host memory pressure, so thrashing cannot be ruled out. A "
            "memory-starved host evicts the local model's weights between requests and measures "
            "paging instead of behaviour. Verify the host is quiesced, or override with "
            "SOAK_SKIP_LOAD_GATE=1."
        )
    if swapout_rate > max_swapout_rate:
        return (
            f"host is paging at {swapout_rate:.0f} swapouts/s, above the {max_swapout_rate:.0f}/s "
            "ceiling; sustained paging evicts the local model's weights between requests "
            "(observed 2026-07-30: ~300s per turn on an 8B), so the run measures paging, not "
            "behaviour. Quiesce the host (close browsers and other memory-heavy apps) or "
            "override with SOAK_MAX_SWAPOUT_RATE=<n>."
        )
    if free_pct < min_free_pct:
        return (
            f"host reports {free_pct:.0f}% memory free, below the {min_free_pct:.0f}% floor; a "
            "starved host evicts the local model's weights between requests and measures paging, "
            "not behaviour. Quiesce the host (close browsers and other memory-heavy apps) or "
            "override with SOAK_MIN_FREE_MEM_PCT=<n>."
        )
    return None


def main(argv: Optional[List[str]] = None) -> int:
    args = parse_args(argv)
    runners = selected_runners(args.only, args.skip)
    skipped = skipped_runner_names(runners)
    substrate = git_substrate(REPO_ROOT)
    carried, resume_note = load_resumable_passes(args.resume_from, substrate)

    if args.dry_run:
        print_plan(runners, args.instance, args.serial, carried=carried, resume_note=resume_note)
        return 0

    # Pre-flight: never spend a cloud model call on a thrashing host. An
    # oversubscribed host times out provider calls and silently falls back to the
    # weak bundled model, invalidating the behavioral gate and burning credit. Abort
    # before the first runner; override with SOAK_MAX_LOAD_PER_CPU or SOAK_SKIP_LOAD_GATE=1.
    threshold = float(os.environ.get("SOAK_MAX_LOAD_PER_CPU", "2.0"))
    min_free_pct = float(os.environ.get("SOAK_MIN_FREE_MEM_PCT", "10"))
    max_swapout_rate = float(os.environ.get("SOAK_MAX_SWAPOUT_RATE", "1000"))
    reason = (preflight_load_gate(host_load_per_cpu(), threshold)
              or preflight_memory_gate(host_memory_free_pct(), host_swapout_rate(),
                                       min_free_pct, max_swapout_rate))
    if reason and os.environ.get("SOAK_SKIP_LOAD_GATE") != "1":
        print(f"PRE-FLIGHT ABORT: {reason}", flush=True)
        return 2

    report_dir = args.report_dir or os.path.join(
        REPO_ROOT, "tmp-soak-suite", time.strftime("%Y%m%d-%H%M%S"))
    os.makedirs(report_dir, exist_ok=True)

    base_env = dict(os.environ)
    # The suite is the NON-INTERACTIVE, serialized orchestrator: it runs every
    # runner unattended (CI / background), so the battery + prompt-compression
    # runners' interactive resource-contention prompt can never be answered here
    # and would fast-fail the gate in 0.1s. Assert quiesce for the child runners
    # (the suite already serializes runs and prints the quiesce recommendation;
    # the adversarial / memory-grounding / answer-fidelity-live runners already
    # self-set this). An operator who wants the prompt can export
    # SOAK_ASSUME_QUIESCED=0.
    base_env.setdefault("SOAK_ASSUME_QUIESCED", "1")
    # The suite runs every runner serially, hammering the host for ~30+ minutes. By
    # the LAST runners the host is loaded, so a fresh clone's managed server can take
    # longer than the default 90s health wait to boot (observed: adversarial timed
    # out at 90s with "connection refused" after an 854s battery, then booted in ~9s
    # alone). Give clone boots generous headroom under sustained load — fast boots
    # still return on first healthy, so there is no cost when the host is quiet.
    base_env.setdefault("SOAK_SERVER_START_TIMEOUT", "240")
    if args.instance:
        base_env["KOPOS_SOAK_INSTANCE"] = args.instance

    # TWO identities, because the suite no longer measures a single model. Most runners route
    # through the live dev/test INSTANCE config; the baseline-primary gate copies the canonical
    # seed baseline over the isolated config, so a different primary serves its turns. A single
    # "model under test" line naming only the instance would put the wrong model at the top of
    # the release's central evidence artifact -- and a headline is believed harder than a row.
    model_identity = instance_model_identity(resolve_instance_dir(args.instance))
    seed_identity = seed_baseline_model_identity()
    seed_runners = sorted(r.name for r in runners if r.env.get("SOAK_BASELINE") == "seed")
    print(f"instance-routed model: {model_identity.get('configured_primary') or 'UNKNOWN'}"
          f" (pinned gguf: {model_identity.get('pinned_gguf') or 'none'})", flush=True)
    if seed_runners:
        print(f"seed-baseline model:   {seed_identity.get('configured_primary') or 'UNKNOWN'}"
              f" (pinned gguf: {seed_identity.get('pinned_gguf') or 'none'})"
              f" -- serves: {', '.join(seed_runners)}", flush=True)
    print("per-runner attribution is authoritative; see each row's model_route.", flush=True)

    # LANES RUN CONCURRENTLY; each lane runs its own stages serially. See LANE_* above for why:
    # a cloud stage spends 97.6% of its latency waiting on a remote model and 2.1% on framework
    # CPU, so running it AFTER a compute-bound local stage rather than beside it spends wall-clock
    # buying nothing. Within a lane, order and serialization are unchanged, so each stage still
    # sees the resource profile it was calibrated against.
    #
    # --serial restores whole-suite serialization. Keep it: when a stage fails only under
    # concurrency, running it serially is how that gets established rather than argued about.
    ordering = {r.name: i for i, r in enumerate(runners, 1)}
    lanes: Dict[str, List[SoakRunner]] = {}
    results: List[Dict[str, object]] = []
    if resume_note:
        print(f"resume: {resume_note}", flush=True)
    for r in runners:
        if r.name in carried:
            i = ordering[r.name]
            print(f"[{i}/{len(runners)}] {r.name}: CARRY FORWARD (from {args.resume_from})", flush=True)
            results.append(carried[r.name])
            continue
        lanes.setdefault(LANE_LOCAL if args.serial else r.lane, []).append(r)

    results_lock = threading.Lock()
    scorecard_path = os.path.join(report_dir, "scorecard.json")

    def write_scorecard(current_results: List[Dict[str, object]], final: bool = False) -> Dict[str, object]:
        ordered = sorted(current_results, key=lambda r: ordering[str(r["name"])])
        failures_now = gate(ordered)
        done_names = {str(r["name"]) for r in ordered}
        pending = [r.name for r in runners if r.name not in done_names]
        sc = {
            "suite": "release-behavioral-soak",
            "substrate": substrate,
            "resumed_from": args.resume_from or "",
            "runners": ordered,
            "passed": (not failures_now) and (not pending),
            "failures": failures_now,
            "report_dir": report_dir,
            # complete==False means stages were omitted or not yet finished. A consumer that reads
            # only "passed" would otherwise treat a partial run as a release gate.
            "complete": (not skipped) and (not pending) and final,
            "skipped": skipped,
            "model_identity": model_identity,
            "seed_baseline_model_identity": seed_identity,
        }
        tmp_path = scorecard_path + ".tmp"
        with open(tmp_path, "w", encoding="utf-8") as f:
            json.dump(sc, f, indent=2)
        os.replace(tmp_path, scorecard_path)
        return sc

    def run_lane(lane: str, lane_runners: List[SoakRunner]) -> None:
        for r in lane_runners:
            env = dict(base_env)
            env.update(r.env)
            # Point runners at a per-runner artifact dir inside the report so any
            # diagnostics they preserve (daemon log, per-turn responses) survive for RCA.
            env["SOAK_ARTIFACT_DIR"] = os.path.join(report_dir, f"{r.name}-artifacts")
            # Concurrent lanes must not fight over a port. Every stage spawns its own isolated
            # instance whose daemon binds BASE_URL's port and derives sidecar ports from it
            # (+1000 embedder, +1001 chat host), so one base port per lane keeps the whole family
            # disjoint. The local lane keeps the historical default, so its behaviour -- and any
            # comparison against previously recorded local runs -- is untouched.
            if lane != LANE_LOCAL:
                env["BASE_URL"] = f"http://localhost:{LANE_BASE_PORTS[lane]}"
            log_path = os.path.join(report_dir, f"{r.name}.log")
            i = ordering[r.name]
            print(f"[{i}/{len(runners)}] {r.name}: running (lane={lane}) -> {log_path}", flush=True)
            res = run_one(r, env, log_path)
            # Stamp the route onto the runner's own row: a suite-level primary alone
            # cannot distinguish a runner that overrode the route from one that did not.
            res["model_route"] = runner_model_route(r)
            res["lane"] = lane
            res["execution"] = "executed"
            status = "PASS" if res["passed"] else f"FAIL (exit {res['exit_code']})"
            print(f"[{i}/{len(runners)}] {r.name}: {status} in {res['duration_s']}s", flush=True)
            with results_lock:
                results.append(res)
                write_scorecard(results, final=False)

    threads = [threading.Thread(target=run_lane, args=(lane, rs), name=f"lane-{lane}", daemon=False)
               for lane, rs in lanes.items()]
    if len(threads) > 1:
        print("lanes: " + ", ".join(f"{k}={len(v)}" for k, v in lanes.items())
              + " -- lanes run CONCURRENTLY, stages within a lane run serially", flush=True)
    for t in threads:
        t.start()
    for t in threads:
        t.join()
    # Report in suite order regardless of which lane finished first, so the scorecard reads the
    # same whether the run was concurrent or serial.
    results.sort(key=lambda r: ordering[str(r["name"])])

    failures = gate(results)
    write_scorecard(results, final=True)

    print("\n=== Release soak suite scorecard ===")
    for res in results:
        print(f"  {res['name']:<18} {'PASS' if res['passed'] else 'FAIL':<5} {res['duration_s']}s  "
              f"{str(res.get('model_route', 'unknown')):<28} {res['log']}")
    if failures:
        print(f"\nSUITE FAILED -- unresolved: {', '.join(failures)}")
        print("Gate-on-resolution: each failure must be RCA'd to a recorded-state")
        print("conclusion (defect->fix->gates, or proven-external->stability criterion)")
        print("before the suite can go green. The tier never excuses a failure.")
        print(f"scorecard: {scorecard_path}")
        return 1
    if skipped:
        print(f"\nSUITE INCOMPLETE -- {len(results)} runners passed, {len(skipped)} NOT RUN: "
              f"{', '.join(skipped)}")
        print("A stage that did not run is not a stage that passed. This run is NOT a release")
        print(f"gate; the omitted stages are still owed. scorecard: {scorecard_path}")
        return 0
    print(f"\nSUITE GREEN -- all {len(results)} runners passed. scorecard: {scorecard_path}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
