#!/usr/bin/env python3
"""Release behavioral-soak orchestration harness (WS-SOAK / v1.3.0).

One command that runs the FULL release behavioral soak suite the way
docs/testing/release-procedure.md prescribes: serialize every runner (one at a
time -- the host cannot run them concurrently without contention skewing
latency/timeout results), route the behavior runners onto the cloud strong model
(DeepSeek) per the release-evidence rule, GATE ON RESOLUTION (every runner must
pass; a severity tier is never a license to ship a failure), and emit one unified
scorecard plus per-runner logs.

This replaces the hand-run sequence of six separate scripts with a single,
serialized, gated, scorecarded entrypoint. The runner registry is extensible: the
answer-fidelity correct-answer-survival inverse-soak registers here as another
SoakRunner once it lands (its `gate_on_resolution` flag is already honored).

Safety: behavioral runners self-manage an isolated server (ManagedServer); this
harness never targets production (~/.roboticus). Pass --instance to override the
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
import time
import tomllib
from typing import Dict, List, Optional

REPO_ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
SCRIPTS = os.path.join(REPO_ROOT, "scripts")

# DeepSeek cloud strong-model route: the canonical release behavioral evidence
# (release-procedure.md, corrected 2026-06-16). Applied to the live behavior
# runners; the embedder/fuzz runners manage their own model/env.
# Match the PRODUCTION primary (~/.roboticus: deepseek/deepseek-v4-flash). The
# soak previously hardcoded deepseek-v4-pro (the slow reasoning variant), which (a)
# did not validate the model production actually serves and (b) took 29-33s on the
# v1.3.0 web/multi-step scenarios, exceeding the 30s per_provider_timeout and
# producing canned provider-fallback failures. Flash is the production model and
# fits the deadline.
DEEPSEEK_ENV = {
    "SOAK_ALLOW_NONLOCAL_MODEL": "1",
    "SOAK_LOCAL_MODEL": "deepseek/deepseek-v4-flash",
}

# The seed baseline's OWN configured primary, with no model override at all. This is the
# HARD v1.7.0 release gate (operator decision 2026-07-23): #326 closes only when BOTH the
# DeepSeek battery AND a run of the canonical seed baseline under its own primary are green.
#
# WHY THE BATTERY CANNOT SUPPLY IT: run-agent-behavior-soak.py applies SOAK_LOCAL_MODEL
# whenever it is set, REGARDLESS of SOAK_BASELINE. So the battery -- which always carries
# DEEPSEEK_ENV -- proves the seed CONFIG, paths and credentials are the base, and never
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


@dataclasses.dataclass(frozen=True)
class SoakRunner:
    name: str  # short stable handle (used by --only)
    title: str  # human description
    argv: List[str]  # command, relative paths resolved against scripts/
    env: Dict[str, str]  # extra env (routing) layered over the parent env
    gate_on_resolution: bool = True  # any failure fails the suite -- no tier excuse


# The full release suite, in serialized execution order. Order matters: the
# embedder gate runs first (a lost embedder invalidates everything downstream),
# the primary battery second (its scorecard is the release artifact), then the
# remaining behavior runners, then the deterministic fuzz/soak loop.
SUITE: List[SoakRunner] = [
    SoakRunner(
        name="embedder",
        title="Embedder-dependent guards on the bundled nomic embedder (isolated bundled-embedder instance, no Ollama; n-gram floor is the failure floor; SKIP=FAIL)",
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
        title="Primary live behavior battery (DeepSeek) -- precondition-10 scorecard artifact",
        argv=["python3", os.path.join(SCRIPTS, "run-agent-behavior-soak.py")],
        env=DEEPSEEK_ENV,
    ),
    SoakRunner(
        # HARD v1.7.0 gate. Deliberately NOT DEEPSEEK_ENV: this is the only stage that
        # measures the shipping local primary the seed baseline declares, so an override
        # here would make the gate unfalsifiable.
        name="baseline-primary",
        title="Canonical seed baseline under its OWN configured primary (no SOAK_LOCAL_MODEL override; bundled local host) -- hard v1.7.0 gate for #326",
        argv=["python3", os.path.join(SCRIPTS, "run-agent-behavior-soak.py")],
        env=SEED_BASELINE_ENV,
    ),
    SoakRunner(
        name="adversarial",
        title="Adversarial regression over tier:live registry cases (DeepSeek)",
        argv=["python3", os.path.join(SCRIPTS, "run-adversarial-soak.py")],
        env=DEEPSEEK_ENV,
    ),
    SoakRunner(
        name="memory-grounding",
        title="Memory grounding / recall behavior (DeepSeek)",
        argv=["python3", os.path.join(SCRIPTS, "run-memory-grounding-soak.py")],
        env=DEEPSEEK_ENV,
    ),
    SoakRunner(
        name="prompt-compression",
        title="Prompt-compression behavior under load (DeepSeek)",
        argv=["python3", os.path.join(SCRIPTS, "run-prompt-compression-soak.py")],
        env=DEEPSEEK_ENV,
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
    ),
    SoakRunner(
        name="answer-fidelity-live",
        title="Answer-fidelity LIVE-integration inverse soak (curated correct answers end-to-end through the clone; DeepSeek)",
        argv=["python3", os.path.join(SCRIPTS, "run-answer-fidelity-live-soak.py")],
        env=DEEPSEEK_ENV,
    ),
    SoakRunner(
        # LOCAL-primary (bundled chat host), NOT DeepSeek: LittleLamb is the tool-decision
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
        "SOAK_SOURCE_ROOT", os.path.join(os.path.expanduser("~"), ".roboticus-dev")))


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
    return config_model_identity(os.path.join(instance_dir, "roboticus.toml"), instance_dir)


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
    p.add_argument("--dry-run", action="store_true", help="print the serialized plan; run nothing")
    p.add_argument("--only", default="", help="run a single runner by name (see --dry-run)")
    p.add_argument("--instance", default=os.environ.get("ROBOTICUS_SOAK_INSTANCE", ""),
                   help="dev/test instance dir for child runners (never production)")
    p.add_argument("--report-dir", default="", help="where to write logs + unified scorecard")
    return p.parse_args(argv)


def selected_runners(only: str) -> List[SoakRunner]:
    if not only:
        return SUITE
    wanted = [n.strip() for n in only.split(",") if n.strip()]
    chosen = [r for r in SUITE if r.name in wanted]
    if not chosen:
        names = ", ".join(r.name for r in SUITE)
        raise SystemExit(f"unknown runner(s) {only!r}; known runners: {names}")
    return chosen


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


def print_plan(runners: List[SoakRunner], instance: str) -> None:
    print("Release behavioral-soak suite -- serialized plan:")
    print(f"  instance: {instance or '(child runner default; dev/test, never production)'}")
    for i, r in enumerate(runners, 1):
        route = ",".join(f"{k}={v}" for k, v in r.env.items()) or "(runner default)"
        print(f"  [{i}/{len(runners)}] {r.name:<18} {r.title}")
        print(f"        route: {route}")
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


def host_swap_used_pct() -> Optional[float]:
    """Percentage of swap in use, or None if it cannot be read.

    Unreadable is NOT treated as zero: a gate that silently passes when its input is
    missing is the failure it exists to prevent. The caller distinguishes the two.
    """
    try:
        out = subprocess.check_output(["sysctl", "-n", "vm.swapusage"], text=True, timeout=5)
    except Exception:
        return None
    nums = re.findall(r"(\d+\.?\d*)M", out)
    if len(nums) < 2:
        return None
    total, used = float(nums[0]), float(nums[1])
    if total <= 0:
        return 0.0
    return (used / total) * 100.0


def preflight_memory_gate(swap_used_pct: Optional[float], threshold: float) -> Optional[str]:
    """Abort reason if the host is memory-thrashing, else None.

    THE GAP THIS CLOSES: preflight_load_gate measures CPU only. On 2026-07-30 the
    seed-baseline stage ran on a host with 0.06GB free, 12.5GB compressed and swap 96.6%
    full. The local 8B's weights were evicted and re-faulted every request, so each turn
    took ~300s instead of seconds -- a 38-scenario stage that would have run for many hours
    while measuring the swap subsystem rather than the model. CPU load was only 1.6/cpu, so
    the existing gate passed it.

    That is the same invalidation the load gate exists to stop, reached by a different road.
    A local-primary soak loads multi-GB weights and is far more sensitive to memory pressure
    than to CPU, so the stage the operator made a HARD release gate is exactly the one the
    old gate could not protect.
    """
    if swap_used_pct is None:
        return (
            "could not read host swap usage, so memory pressure cannot be ruled out. A "
            "memory-thrashing host evicts the local model's weights between requests and "
            "measures the swap subsystem instead of the model. Verify the host is quiesced, "
            "or override with SOAK_SKIP_LOAD_GATE=1."
        )
    if swap_used_pct > threshold:
        return (
            f"host swap is {swap_used_pct:.0f}% used, above the {threshold:.0f}% ceiling; a "
            "memory-thrashing host evicts the local model's weights between requests (observed "
            "2026-07-30: ~300s per turn on an 8B with swap 96.6% full), so the run measures "
            "paging, not behaviour. Quiesce the host (close browsers/apps holding memory) or "
            "override with SOAK_MAX_SWAP_USED_PCT=<n>."
        )
    return None


def main(argv: Optional[List[str]] = None) -> int:
    args = parse_args(argv)
    runners = selected_runners(args.only)

    if args.dry_run:
        print_plan(runners, args.instance)
        return 0

    # Pre-flight: never spend a cloud model call on a thrashing host. An
    # oversubscribed host times out provider calls and silently falls back to the
    # weak bundled model, invalidating the behavioral gate and burning credit. Abort
    # before the first runner; override with SOAK_MAX_LOAD_PER_CPU or SOAK_SKIP_LOAD_GATE=1.
    threshold = float(os.environ.get("SOAK_MAX_LOAD_PER_CPU", "2.0"))
    swap_threshold = float(os.environ.get("SOAK_MAX_SWAP_USED_PCT", "50"))
    reason = (preflight_load_gate(host_load_per_cpu(), threshold)
              or preflight_memory_gate(host_swap_used_pct(), swap_threshold))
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
        base_env["ROBOTICUS_SOAK_INSTANCE"] = args.instance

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

    results: List[Dict[str, object]] = []
    for i, r in enumerate(runners, 1):
        env = dict(base_env)
        env.update(r.env)
        # Point runners at a per-runner artifact dir inside the report so any
        # diagnostics they preserve (daemon log, per-turn responses) survive for RCA.
        env["SOAK_ARTIFACT_DIR"] = os.path.join(report_dir, f"{r.name}-artifacts")
        log_path = os.path.join(report_dir, f"{r.name}.log")
        print(f"[{i}/{len(runners)}] {r.name}: running (serialized) -> {log_path}", flush=True)
        res = run_one(r, env, log_path)
        # Stamp the route onto the runner's own row: a suite-level primary alone
        # cannot distinguish a runner that overrode the route from one that did not.
        res["model_route"] = runner_model_route(r)
        status = "PASS" if res["passed"] else f"FAIL (exit {res['exit_code']})"
        print(f"[{i}/{len(runners)}] {r.name}: {status} in {res['duration_s']}s", flush=True)
        results.append(res)

    failures = gate(results)
    scorecard = {
        "suite": "release-behavioral-soak",
        "runners": results,
        "passed": not failures,
        "failures": failures,
        "report_dir": report_dir,
        "model_identity": model_identity,
        "seed_baseline_model_identity": seed_identity,
    }
    scorecard_path = os.path.join(report_dir, "scorecard.json")
    with open(scorecard_path, "w") as f:
        json.dump(scorecard, f, indent=2)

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
    print(f"\nSUITE GREEN -- all {len(results)} runners passed. scorecard: {scorecard_path}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
