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

if _failures:
    print(f"\n{len(_failures)} check(s) failed")
    sys.exit(1)
print("\nall soak latency-attribution checks passed")
