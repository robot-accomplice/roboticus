# Test that the latency gate asserts on the latency the FRAMEWORK is responsible for, not the wall
# clock. Run: uv run python scripts/test_soak_latency_attribution.py
#
# Why this exists: this suite gates the framework, but check_latency measured total turn time, which
# on a local-primary run is overwhelmingly the model generating -- weights we do not ship, on
# hardware we do not control. Measured over the 95 model-bearing turns of the 2026-08-08
# baseline-primary run: mean turn 427.7s, of which 423.7s was the model and 4.0s was us (99.1% vs
# 1.26%). The turn that FAILED the gate ran 539.8s with 538.4s of model and 1.4 SECONDS of
# framework, on a turn doing real work (5 model calls, 4 tool calls including the memory read the
# scenario exists to require).
#
# It was also rewarding the wrong thing. The shape that historically PASSED this check was a 183s
# turn with ZERO tool calls: a confabulated answer, fast precisely because it did no work. Fixing
# the confabulation made the turn slower and "failed" the release.
#
# This is not a loosened gate, and these cases exist to prove it: a framework-bound turn must still
# fail, and a turn with no attribution must fall back to gating on total rather than silently
# passing. The same run contained a turn that spent 160.5s -- 60.3% of its total -- inside the
# framework on a single tool call; total-latency gating drowned that out, framework gating leads
# with it.
import importlib.util
import pathlib
import sys

_spec = importlib.util.spec_from_file_location(
    "bsoak", pathlib.Path(__file__).resolve().parent / "run-agent-behavior-soak.py")
mod = importlib.util.module_from_spec(_spec)
sys.modules["bsoak"] = mod
try:
    _spec.loader.exec_module(mod)
except SystemExit:
    pass

_failures = []


def check(label, cond):
    print(("  [ok  ] " if cond else "  [FAIL] ") + label)
    if not cond:
        _failures.append(label)


chk = mod.check_latency_with_limit(300.0)

# The real turn from the run: 539.8s wall clock, 1.4s of it ours. It must PASS -- the model's
# throughput on this box is not a defect in our code, and gating on it blocks a release for it.
ok, msg = chk({"_latency_s": 539.85, "_framework_latency_ms": 1411}, "")
check("a MODEL-bound turn passes (539.8s total, 1.4s framework)", ok)
check("total latency stays in the message, so attribution is not lost", "total=539.85s" in msg)

# The load-bearing case. If a framework-bound turn passed, this change would have turned a gate
# into decoration.
ok2, _ = chk({"_latency_s": 400.0, "_framework_latency_ms": 320000}, "")
check("a FRAMEWORK-bound turn still FAILS (320s of framework against a 300s budget)", not ok2)

# Framework time is what the verdict leads with, so a reader sees the number that is ours first.
_, msg3 = chk({"_latency_s": 266.0, "_framework_latency_ms": 160524}, "")
check("the verdict leads with framework latency", msg3.startswith("framework_latency="))

# A payload with no attribution must not become a free pass: fall back to total and say so.
ok4, msg4 = chk({"_latency_s": 900.0}, "")
check("missing attribution falls back to gating on TOTAL (900s vs 300s fails)", not ok4)
check("and the message admits it fell back", "no framework attribution" in msg4)

# The verdict must NAME what it measured. This suffix was the literal string "model-bound" on
# every passing turn, so filesystem_count_only -- 19.05s of framework inside a 19.13s turn, a
# direct stage with no model call at all -- was reported as model-bound in the line an
# investigator reads first.
_, msg_fw = chk({"_latency_s": 19.13, "_framework_latency_ms": 19050}, "")
check("a framework-dominated turn is NOT labelled model-bound", "model_attempts" not in msg_fw)
check("and it says so positively", "framework_overhead" in msg_fw)

_, msg_md = chk({"_latency_s": 500.0, "_framework_latency_ms": 1400}, "")
check("a genuinely model-bound turn still says so", "model_attempts" in msg_md)

# The recorded contributor wins over the fallback when the payload carries one.
_, msg_rec = chk({"_latency_s": 300.0, "_framework_latency_ms": 1000,
                  "_primary_latency_contributor": "operator_approval_wait"}, "")
check("a recorded contributor is used verbatim", "operator_approval_wait" in msg_rec)

# --- what gets SUBTRACTED to produce that framework number ------------------------------------
#
# The residue is only as honest as the deductions. Time the framework merely WAITED on -- the model
# generating, a tool running, an operator deciding -- is not framework cost, and each has to be
# deducted from its own event or it lands in the residue by default. An operator who takes four
# minutes to approve a gated tool call would otherwise be recorded as four minutes of framework
# latency and fail the gate above on a turn where the system did nothing wrong.
summary = {"total_ms": 100000}
events = [
    {"event_type": "model_attempt_finished", "duration_ms": 40000, "details": {"latency_ms": 40000}},
    {"event_type": "tool_call_finished", "duration_ms": 20000, "details": {"duration_ms": 20000}},
    {"event_type": "tool_call_approved", "duration_ms": 30000, "details": {}},
]
bd = mod.latency_breakdown_from_diagnostics(summary, events)
check("an operator's approval wait is deducted, not billed to the framework",
      bd["framework_latency_ms"] == 10000)
check("and it is reported in its own field rather than folded away",
      bd["approval_wait_ms"] == 30000)
check("with the model still the largest slice, the contributor stays the model",
      bd["primary_latency_contributor"] == "model_attempts")

# Now let the human genuinely dominate: 240s of an operator deciding against a 40s model call.
bd_human = mod.latency_breakdown_from_diagnostics({"total_ms": 300000}, [
    {"event_type": "model_attempt_finished", "duration_ms": 40000, "details": {"latency_ms": 40000}},
    {"event_type": "tool_call_approved", "duration_ms": 240000, "details": {}},
])
check("a turn dominated by the approval wait names the operator, not the system",
      bd_human["primary_latency_contributor"] == "operator_approval_wait")

# A DENIED decision is the same wait -- the operator spent the time either way.
bd_denied = mod.latency_breakdown_from_diagnostics(summary, [
    {"event_type": "tool_call_denied_by_approval", "duration_ms": 30000, "details": {}},
])
check("a denied decision deducts the same wait as an approved one",
      bd_denied["approval_wait_ms"] == 30000)

# Tool cost is read from the event's own duration, which the emitter now stamps with the tool's
# measured elapsed (loop_progress.go records it TIMED). Before that it was the gap since the
# previous event, which is a different quantity that happened to be near it.
bd_tool = mod.latency_breakdown_from_diagnostics({"total_ms": 5000}, [
    {"event_type": "tool_call_finished", "duration_ms": 1500, "details": {"duration_ms": 1500}},
])
check("tool execution is deducted from the framework's bill",
      bd_tool["tool_latency_ms"] == 1500 and bd_tool["framework_latency_ms"] == 3500)

# KOP-209: with the engine's reconciled split present, unmeasured time is RESIDUAL, not framework.
# A 60s turn: 40s model, 5s tool, 3s of framework stages, 12s nothing measured (a lost tool
# duration, say). The derived split would call 15s framework; the reconciled one says 3s and 12s.
bd_rec = mod.latency_breakdown_from_diagnostics(
    {"total_ms": 60000, "total_inference_ms": 40000, "tool_ms": 5000,
     "framework_stage_ms": 3000, "residual_ms": 12000},
    [{"event_type": "model_attempt_finished", "duration_ms": 40000, "details": {"latency_ms": 40000}}])
check("reconciled rows report framework stage time, not total minus the rest",
      bd_rec["framework_latency_ms"] == 3000 and bd_rec["tool_latency_ms"] == 5000)
check("and the unmeasured time is surfaced as residual",
      bd_rec["residual_ms"] == 12000)
check("a pre-migration row has no residual rather than a fake zero",
      mod.latency_breakdown_from_diagnostics({"total_ms": 5000}, [])["residual_ms"] is None)

# KOP-208: a leg must reconcile. A fake clock makes each interval exact.
class FakeClock:
    def __init__(self):
        self.t = 0.0

    def __call__(self):
        return self.t


def fresh_leg_clock():
    fc = FakeClock()
    mod.LEG_CLOCK = mod.LegClock(clock=fc)
    mod.LEG_CLOCK.start()
    return fc


fc = fresh_leg_clock()
with mod.LEG_CLOCK.span("startup"):
    fc.t += 10
mod.LEG_CLOCK.add("turn_setup", 30)
fc.t += 30
with mod.LEG_CLOCK.span("pause"):
    fc.t += 1.5
mod.LEG_CLOCK.stop()
leg = mod.LEG_CLOCK.summary()
check("a leg whose every interval is attributed reconciles with zero residual",
      leg["reconciles"] and leg["residual_s"] == 0 and leg["wall_clock_s"] == 41.5)

# The guard must be able to FIND something, or it proves nothing: the 54-59% blind spot this ticket
# came from was exactly an interval with no bucket.
fc = fresh_leg_clock()
with mod.LEG_CLOCK.span("turn_probe"):
    fc.t += 40
fc.t += 60  # setup work nobody attributed
mod.LEG_CLOCK.stop()
leg = mod.LEG_CLOCK.summary()
check("an unattributed interval shows as residual and fails reconciliation",
      not leg["reconciles"] and leg["residual_s"] == 60 and leg["residual_fraction"] == 0.6)

# timed_turn: the turn to turn_<role>, the evidence fetch after it to the harness, and the role's
# model/framework split summed so a leg-time change can be attributed.
fc = fresh_leg_clock()


def fake_send(prompt, session_id, **_kw):
    fc.t += 12
    return {"_latency_s": 9.0, "_latency_breakdown": {
        "model_latency_ms": 7000, "tool_latency_ms": 500, "framework_latency_ms": 1000,
        "approval_wait_ms": 0, "residual_ms": 500}}


mod.timed_turn("setup", fake_send, "hi", "s1")
mod.timed_turn("setup", lambda *a, **k: (setattr(fc, "t", fc.t + 2) or {"_latency_s": 2.0}), "x", "s1")
leg = mod.LEG_CLOCK.summary()
check("a turn's own time and its evidence fetch go to separate buckets",
      leg["buckets_s"] == {"turn_setup": 11.0, "harness_evidence": 3.0} and leg["reconciles"])
check("setup turns carry model/framework attribution, and a turn without it is counted, not lost",
      leg["turn_attribution_ms_by_role"]["setup"]["model_latency_ms"] == 7000
      and leg["turns_by_role"]["setup"] == 2 and leg["unattributed_turns_by_role"]["setup"] == 1)


def failing_send(*_a, **_k):
    fc.t += 5
    raise TimeoutError("boom")


try:
    mod.timed_turn("probe", failing_send, "x", "s1")
except TimeoutError:
    pass
check("a failed turn still bills its elapsed time, so an error cannot hide an interval",
      mod.LEG_CLOCK.summary()["buckets_s"].get("turn_probe") == 5.0)

if _failures:
    print(f"\n{len(_failures)} check(s) failed")
    sys.exit(1)
print("\nall soak latency-attribution checks passed")
