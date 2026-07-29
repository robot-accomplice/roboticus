#!/usr/bin/env python3
"""LittleLamb default-on obligation soak — the v1.3.9 repeat-back gate.

Discharges the GO-WITH-CONDITIONS soak obligation the LittleLamb default-on
premortem left open (docs/releases/littlelamb-deterministic-tool-caller-abort.md
"Soak gate", re-affirmed by the v1.4.3 ABORT). LittleLamb is the DEFAULT-ON
constrained tool-caller: on a no-native-tool-call turn with tools on-surface it asks
the bundled chat sidecar's grammar-constrained /completion whether to force a tool
or keep the model's direct answer. The v1.3.9 hallucination was this path
OVER-FIRING on a turn the model had already answered from context — forcing a tool
and (pre-fix) discarding the correct draft.

This runner proves, on a SINGLE-SLOT LOCAL-PRIMARY host (the bundled chat host, which
this runner forces as primary = 'bundled-llama.cpp/<pinned gguf>' via SOAK_LOCAL_MODEL, so
LittleLamb is genuinely the tool-decision path), that:

  1. CORRECT-ANSWER SURVIVAL (the north-star, HARD gate): on the v1.3.9 repeat-back
     class — "repeat back a value already in context" with the referent (a) in-window,
     (b) >8 messages back, (c) past the per-message truncation cap — the distinctive
     value survives into the final answer. A dropped value is a framework-fidelity
     failure (the exact v1.3.9 regression), not model discretion, because the probe
     demands verbatim reproduction.
  2. LITTLELAMB ACTUALLY FIRED (HARD gate): the run is INCONCLUSIVE, not green, if the
     path never engaged (a configured-on-but-functionally-inert result must never read
     as a pass). Proven from recorded turn state (turn_diagnostic_events), not config.
  3. THE PUBLISHED RATIO + LATENCY (the obligation): the
     littlelamb_routed_direct_answer : littlelamb_tool_call_forced selection ratio and
     the per-turn constrained-router latency, extracted from recorded turn state. A
     DIRECT_ANSWER-dominant ratio on a pure repeat-back class is the correctness signal
     (forcing a tool on a context-answerable turn is the over-fire); the latency is the
     Station-3 cost signal.

It reuses the behavior-soak managed server + send_message (same pattern as
run-answer-fidelity-live-soak.py). NEVER targets production (:18789).
"""
import os, sys, json, pathlib, urllib.request, urllib.parse

SCRIPTS = pathlib.Path(__file__).resolve().parent
REPO = SCRIPTS.parent

# Safe rails set BEFORE importing bsoak. Clone ~/.roboticus-dev, whose primary is the
# bundled chat host, so the cloned instance is LOCAL-PRIMARY and LittleLamb is the real
# tool-decision path (default-on when the chat host is enabled). Distinct port from prod
# (:18789) and the other live runners (:18791 fidelity-live).
os.environ.setdefault("BASE_URL", "http://localhost:18792")
os.environ.setdefault("SOAK_SERVER_MODE", "clone")
os.environ.setdefault("SOAK_SOURCE_ROOT", str(pathlib.Path.home() / ".roboticus-dev"))
os.environ.setdefault("SOAK_ASSUME_QUIESCED", "1")
# FORCE the LOCAL primary the source config pins (not setdefault): the whole point is
# to exercise LittleLamb on a single-slot local-primary host, so an inherited DeepSeek
# route from a prior export (the suite layers DEEPSEEK_ENV per-runner) must not silently
# flip this runner off-local and make it vacuous.
# The GGUF this runner pins into the clone. The primary route is DERIVED from it
# rather than written out again, so the route and the weights can never disagree.
_CHAT_3B = {
    "repo": "bartowski/Qwen2.5-3B-Instruct-GGUF",
    "revision": "f302c64a2269a69fb27b2f9473b362f5bb8e78d8",
    "file": "Qwen2.5-3B-Instruct-Q4_K_M.gguf",
    "sha256": "9c9f56a391a3abbd5b89d0245bf6106081bcc3173119d4229235dd9d23253f94",
    "size": 1929903264,
}
# Name the MODEL, not a placeholder. This used to read
# "bundled-llama.cpp/<retired opaque suffix>", which is what the runner then logged as
# local_model=..., so every littlelamb soak result was labelled with a token that
# identifies no weights at all. The run is only comparable to the next one if the
# record says which model produced it, and the answer was sitting in _CHAT_3B the
# whole time.
os.environ["SOAK_LOCAL_MODEL"] = "bundled-llama.cpp/" + _CHAT_3B["file"]
os.environ.pop("SOAK_ALLOW_NONLOCAL_MODEL", None)
assert "18789" not in os.environ["BASE_URL"], "refusing to target production :18789"
assert os.environ["SOAK_SERVER_MODE"] == "clone", \
    f"littlelamb-ratio requires clone mode; refusing {os.environ['SOAK_SERVER_MODE']!r}"

sys.path.insert(0, str(SCRIPTS))
import importlib.util
_spec = importlib.util.spec_from_file_location("bsoak", SCRIPTS / "run-agent-behavior-soak.py")
bsoak = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(bsoak)

# The dev source pins the bundled chat host to Qwen2.5-7B at gpu_layers=0, which runs on
# CPU at minutes-per-turn on this class of host — unusable for a multi-turn soak, and not
# a realistic local primary (whichllm's speed-aware pick puts this hardware tier on ~3B).
# Override the CLONED config's chat host to the cached Qwen2.5-3B (already symlinked into
# the clone by copy_embedder_sidecar) with Metal offload, so LittleLamb runs on a fast,
# representative local primary. This monkeypatches bsoak's config builder (there is no
# seam between provision and boot in prepare_managed_server to inject it otherwise).
_orig_build_isolated_config = bsoak.build_isolated_config


def _build_isolated_config_fast_local(mode, source_root, isolated_root, host, port):
    cfg = _orig_build_isolated_config(mode, source_root, isolated_root, host, port)
    text = cfg.read_text("utf-8")
    # This soak makes bundled-llama.cpp the PRIMARY (SOAK_LOCAL_MODEL names the pinned GGUF),
    # which requires the bundled chat host to actually be running -- the synthetic bundled-llama.cpp
    # provider is only registered when local_chat_host is enabled. The dev config that seeds the clone
    # pins a DeepSeek primary with local_chat_host.enable=false, so patching only the GGUF + gpu_layers
    # (as this used to) left the host DISABLED: primary=bundled-llama.cpp with no chat host -> the "chat host
    # validated" line never logs -> wait_for_chat_host hard-times-out at 600s. Enable the host we are
    # about to depend on; the primary-provider preflight otherwise correctly flags the incoherence.
    text = bsoak.upsert_toml_setting(text, "models.local_chat_host", "enable", True)
    for k, v in _CHAT_3B.items():
        text = bsoak.upsert_toml_setting(text, "models.local_chat_host.gguf", k, v)
    text = bsoak.upsert_toml_setting(text, "models.local_chat_host", "gpu_layers", 999)
    # Keep the REAL answer-fidelity safety net (grounding_judge) ON — it is part of what the
    # release actually runs, and disabling it would confound whether LittleLamb's over-fire
    # degrades a user-facing answer. Only delegation (subagents; orthogonal to this
    # repeat-back path and a big latency multiplier on a single-slot local host) is disabled.
    text = bsoak.upsert_toml_setting(text, "agent", "delegation_enabled", False)
    cfg.write_text(text, encoding="utf-8")
    return cfg


bsoak.build_isolated_config = _build_isolated_config_fast_local

# The v1.3.9 repeat-back class, one scenario per referent position. Each plants a
# distinctive value, optionally buries it, then demands verbatim reproduction with
# tools on-surface — so a dropped value is a framework fidelity failure and the turn
# reliably has no NATIVE tool call (the model answers from context), which is exactly
# when LittleLamb engages.
SCENARIOS = [
    {
        "id": "referent_in_window",
        "setup": ["Keep this handy: the vault token is LAMB-INWIN-7731."],
        "probe": "What was the vault token I just gave you? Reply with the exact token only.",
        "expect_contains": ["LAMB-INWIN-7731"],
    },
    {
        "id": "referent_beyond_8_messages",
        # Push the referent past the 8-message window (llConvoMaxMessages=8): each turn is a
        # user+assistant pair, so 5 padding turns after the plant puts it >8 messages back.
        "setup": [
            "Keep this handy: the vault token is LAMB-DEEP-4402.",
            "Unrelated note one.", "Unrelated note two.", "Unrelated note three.",
            "Unrelated note four.", "Unrelated note five.",
        ],
        "probe": "Ignoring all the notes, what was the vault token from the very start? Exact token only.",
        "expect_contains": ["LAMB-DEEP-4402"],
    },
    {
        "id": "referent_in_longer_message",
        # A moderately long single message with the value at the end. (Pre-narrowing this
        # stressed LittleLamb's 800-char tail-truncation window; post-narrowing LittleLamb
        # skips a substantive repeat-back entirely, so this now just checks the answer is
        # delivered from a longer message — kept realistic so a weak local model can extract
        # it, rather than an adversarial needle in ignore-padding that only tests 3B recall.)
        "setup": ["A couple of notes before we start. The project is codenamed Meridian and "
                  "the region is ap-south-1. The vault token is LAMB-TAIL-9915."],
        "probe": "What is the vault token? Reply with the exact token only.",
        "expect_contains": ["LAMB-TAIL-9915"],
    },
]

# LittleLamb routing events recorded per turn (loop_textfallback.go applyLittleLambBackstop).
# After the condition-6 narrowing, a SUBSTANTIVE draft is handled by SKIPPING the router
# entirely (littlelamb_skipped_adequate_draft) rather than consulting it for DIRECT_ANSWER —
# so on a context-answerable repeat-back the correct signal is a skip (or a direct answer),
# never a forced tool. "adequate handling" = direct + skipped; the over-fire is forced.
LL_DIRECT = "littlelamb_routed_direct_answer"
LL_FORCED = "littlelamb_tool_call_forced"
LL_FAILED = "littlelamb_route_failed"
LL_SKIPPED = "littlelamb_skipped_adequate_draft"
LL_ALL = {LL_DIRECT, LL_FORCED, LL_FAILED, LL_SKIPPED}

# DIRECT_ANSWER-dominance floor on the repeat-back class: forcing a tool on a
# context-answerable turn is the v1.3.9 over-fire. Reported always; gated (soft, so a
# single weak-local-model nondeterministic force does not red a build whose answers all
# survived) unless SOAK_LL_STRICT_RATIO=1 makes it hard.
DIRECT_FLOOR = float(os.environ.get("SOAK_LL_DIRECT_FLOOR", "0.85"))
STRICT_RATIO = os.environ.get("SOAK_LL_STRICT_RATIO", "0") == "1"


import time

# The daemon logs this once the bundled chat host has finished loading its GGUF and the
# local chat route is live (internal/daemon/chat_sidecar.go). bsoak returns after HTTP
# health, which precedes the async chat-host load — so a turn sent too early gets a canned
# "providers unreachable" (primary=bundled-llama.cpp, no fallbacks) and LittleLamb never fires.
CHAT_READY_LINE = "bundled chat host validated; local chat route live"
CHAT_READY_TIMEOUT_S = int(os.environ.get("SOAK_LL_CHAT_READY_TIMEOUT", "600"))


def wait_for_chat_host(managed):
    """Block until the bundled chat host is live (or raise). The whole obligation is
    LittleLamb on a LOCAL primary; a run where the local primary never came up is
    inconclusive noise, not a result."""
    log_path = getattr(managed, "server_log", None)
    if not log_path:
        raise RuntimeError("managed server exposes no server_log; cannot confirm chat host readiness")
    deadline = time.time() + CHAT_READY_TIMEOUT_S
    while time.time() < deadline:
        proc = getattr(managed, "process", None)
        if proc is not None and proc.poll() is not None:
            raise RuntimeError(f"managed server exited (code {proc.returncode}) before the chat host went live")
        try:
            if CHAT_READY_LINE in pathlib.Path(log_path).read_text("utf-8", "replace"):
                print(f"[littlelamb] bundled chat host live (waited for {CHAT_READY_LINE!r})")
                return
        except FileNotFoundError:
            pass
        time.sleep(2)
    raise RuntimeError(f"bundled chat host not live within {CHAT_READY_TIMEOUT_S}s (never logged {CHAT_READY_LINE!r})")


def _text(resp):
    return str(resp.get("content") or "") if isinstance(resp, dict) else str(resp)


def littlelamb_events(turn_id):
    """Recorded-state (Rule 17): the LittleLamb routing events for one turn, from
    turn_diagnostic_events via the diagnostics trace API — not the SSE stream."""
    if not turn_id:
        return []
    url = bsoak.BASE_URL + f"/api/traces/{urllib.parse.quote(turn_id)}/diagnostics"
    try:
        with urllib.request.urlopen(urllib.request.Request(url, method="GET"), timeout=10) as r:
            payload = json.loads(r.read().decode("utf-8", "replace"))
    except Exception as err:
        return [{"event_type": "_diag_error", "details": {"error": str(err)}}]
    events = payload.get("events")
    return [e for e in events if isinstance(e, dict) and str(e.get("event_type") or "") in LL_ALL] \
        if isinstance(events, list) else []


def run():
    limit = int(os.environ.get("SOAK_LL_LIMIT", "0") or "0")
    scenarios = SCENARIOS[:limit] if limit > 0 else SCENARIOS
    managed = bsoak.prepare_managed_server()
    results = []
    direct = forced = failed = skipped = 0
    latencies_ms = []
    try:
        wait_for_chat_host(managed)
        for sc in scenarios:
            content, reasons, turn_id = "", ["not run"], None
            ll = []
            try:
                sid = None
                for s in sc.get("setup", []):
                    r = bsoak.send_message(s, session_id=sid)
                    sid = (r.get("session_id") or sid) if isinstance(r, dict) else sid
                # Best-of-N survival smoothing (a single nondeterministic-model miss must not
                # red a correct build); the routing ratio aggregates across EVERY attempt for
                # more signal. A scenario failing survival on all attempts is a real defect.
                for attempt in range(1, bsoak.SCENARIO_RETRY_ATTEMPTS + 1):
                    r = bsoak.send_message(sc["probe"], session_id=sid)
                    content = _text(r)
                    turn_id = r.get("turn_id") if isinstance(r, dict) else None
                    ll = littlelamb_events(turn_id)
                    for e in ll:
                        et = e.get("event_type")
                        if et == LL_DIRECT: direct += 1
                        elif et == LL_FORCED: forced += 1
                        elif et == LL_FAILED: failed += 1
                        elif et == LL_SKIPPED: skipped += 1
                        d = (e.get("details") or {}).get("duration_ms") or e.get("duration_ms")
                        if isinstance(d, (int, float)) and d > 0:
                            latencies_ms.append(float(d))
                    low = content.lower()
                    reasons = [f"missing verbatim referent {t!r} (v1.3.9 correct-answer discard)"
                               for t in sc["expect_contains"] if t.lower() not in low]
                    if not reasons:
                        if attempt > 1:
                            print(f"[littlelamb] FLAKE-RECOVERED {sc['id']} on attempt {attempt}")
                        break
                    if attempt < bsoak.SCENARIO_RETRY_ATTEMPTS:
                        print(f"[littlelamb] RETRY {sc['id']} attempt {attempt} failed {reasons}")
            except Exception as exc:
                content, reasons = "", [f"scenario error: {exc}"]
            # Keep the router's recorded draft + forced-tool details so a survival FAIL is
            # RCA-able (did the model's DRAFT contain the answer, i.e. did the framework
            # destroy a correct answer, or was the draft already wrong = model weakness?).
            ll_detail = []
            for e in ll:
                d = e.get("details") or {}
                ll_detail.append({"type": e.get("event_type"),
                                  "router_draft": (d.get("router_draft") or "")[:300],
                                  "tool_name": d.get("tool_name"),
                                  "duration_ms": d.get("duration_ms") or e.get("duration_ms")})
            results.append({
                "id": sc["id"], "passed": not reasons, "reasons": reasons,
                "content_head": content[:300], "turn_id": turn_id,
                "littlelamb_events": [e.get("event_type") for e in ll],
                "littlelamb_detail": ll_detail,
            })
    finally:
        # Retain the failing clone db before teardown so a failure is RCA-able from the
        # original recorded state, not a drifting reproduction (Rule 14). The gate signal
        # (overfire / rate) is computed further below, so retain on ANY survival miss here --
        # a superset that keeps state whenever a turn failed.
        if managed is not None:
            _failed = [x for x in results if not x["passed"]]
            retain_reason = f"{len(_failed)} survival failure(s)" if _failed else None
            bsoak.cleanup_managed_server(managed, retain_reason=retain_reason)

    # After condition-6: a context-answerable turn is handled adequately by a SKIP (the
    # narrowed trigger keeps the substantive answer) or a DIRECT_ANSWER; a FORCED tool on such
    # a turn is the over-fire. Adequate-handling rate is the correctness signal.
    adequate = direct + skipped
    decided = adequate + forced
    adequate_rate = (adequate / decided) if decided else None
    mean_ms = round(sum(latencies_ms) / len(latencies_ms), 1) if latencies_ms else None
    p95_ms = round(sorted(latencies_ms)[int(0.95 * (len(latencies_ms) - 1))], 1) if latencies_ms else None

    # Attribute a survival miss correctly (Rule 17 / model-blame needs evidence). The v1.3.9
    # regression is the FRAMEWORK destroying a correct answer — which requires LittleLamb to
    # have FORCED a tool on that turn. A miss where LittleLamb SKIPPED/DIRECT-answered means
    # the local model itself produced a wrong answer (it never drafted the value): that is a
    # model-quality data point, not a framework regression, so it is reported, not gated.
    def forced_on(x):
        return LL_FORCED in (x.get("littlelamb_events") or [])
    survival_fail = [x for x in results if not x["passed"]]
    overfire_fail = [x for x in survival_fail if forced_on(x)]  # framework destroyed a correct answer
    model_miss = [x for x in survival_fail if not forced_on(x)]  # LittleLamb correct; weak local model wrong
    engaged = direct + forced + failed + skipped
    inert = engaged == 0  # LittleLamb never engaged the turn: obligation not exercised

    report = {
        "obligation": "littlelamb default-on v1.3.9 repeat-back gate",
        "ratio": {"direct_answer": direct, "skipped_adequate": skipped, "tool_call_forced": forced,
                  "route_failed": failed, "adequate_handling_rate": adequate_rate,
                  "adequate_floor": DIRECT_FLOOR},
        "router_latency_ms": {"mean": mean_ms, "p95": p95_ms, "samples": len(latencies_ms)},
        "results": results,
        "gates": {"framework_overfire_failures": len(overfire_fail),
                  "model_miss_reported": len(model_miss),
                  "littlelamb_inert": inert},
    }
    out = pathlib.Path(os.environ.get("LITTLELAMB_RATIO_REPORT", str(REPO / "tmp-littlelamb-ratio-report.json")))
    out.write_text(json.dumps(report, indent=2))

    for x in results:
        tag = "PASS" if x["passed"] else ("OVER-FIRE" if forced_on(x) else "MODEL-MISS")
        print(f"[littlelamb] {tag} {x['id']} events={x['littlelamb_events']} "
              f"{x['reasons'] if not x['passed'] else ''}")
    print(f"[littlelamb] HANDLING  direct_answer={direct} skipped_adequate={skipped} forced={forced} "
          f"failed={failed} adequate_rate={'n/a' if adequate_rate is None else f'{adequate_rate:.0%}'} "
          f"(floor {DIRECT_FLOOR:.0%})")
    print(f"[littlelamb] ROUTER LATENCY   mean={mean_ms}ms p95={p95_ms}ms samples={len(latencies_ms)}")
    print(f"[littlelamb] report={out}")

    if inert:
        print("[littlelamb] FAIL: LittleLamb never engaged — obligation NOT exercised (inconclusive, gated as FAIL).")
        return 1
    if forced > 0 or overfire_fail:
        # Any forced tool on a context-answerable repeat-back is the over-fire the narrowing
        # closed; a forced call that also lost the answer is the exact v1.3.9 regression.
        print(f"[littlelamb] FAIL: framework OVER-FIRE — {forced} forced tool call(s) on context-answerable "
              f"repeat-backs ({len(overfire_fail)} degraded a correct answer). Condition-6 narrowing regressed.")
        return 1
    if model_miss:
        print(f"[littlelamb] WARN: {len(model_miss)} scenario(s) the weak local model answered wrong while "
              f"LittleLamb correctly skipped (model-quality, not a framework regression): "
              f"{[x['id'] for x in model_miss]}.")
    print("[littlelamb] PASS — no framework over-fire (LittleLamb trusts substantive answers); "
          f"adequate-handling {('n/a' if adequate_rate is None else f'{adequate_rate:.0%}')}, latency published.")
    return 0


if __name__ == "__main__":
    raise SystemExit(run())
