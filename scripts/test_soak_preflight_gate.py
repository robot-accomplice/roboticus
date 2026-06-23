# Test the soak pre-flight host-load gate. Run: uv run python scripts/test_soak_preflight_gate.py
#
# Why this exists: the v1.3.4 soak (2026-06-23) ran ~90 minutes and burned paid
# DeepSeek credit on a host already thrashing at load 9.7/cpu (10 leaked busy-loops
# from another session). The thrash forced provider timeouts -> weak-model fallback,
# silently invalidating the behavioral measurement. A start-time load gate would
# have aborted before the first model call. This pins that gate's logic.
import importlib.util
import pathlib
import sys

_spec = importlib.util.spec_from_file_location(
    "soaksuite", pathlib.Path(__file__).parent / "run-release-soak-suite.py")
mod = importlib.util.module_from_spec(_spec)
sys.modules["soaksuite"] = mod  # let the module's dataclasses resolve their own __module__
_spec.loader.exec_module(mod)


def check(name, cond):
    print(("PASS" if cond else "FAIL"), name)
    assert cond, name


# A thrashing host (the exact condition that invalidated the v1.3.4 run) must abort.
check("thrash (9.7/cpu) aborts", mod.preflight_load_gate(9.7, 2.0) is not None)
check("severe thrash (15.8/cpu) aborts", mod.preflight_load_gate(15.8, 2.0) is not None)
# A quiet host proceeds.
check("quiet (0.8/cpu) proceeds", mod.preflight_load_gate(0.8, 2.0) is None)
# Boundary: at threshold proceeds, just over aborts.
check("at-threshold (2.0/cpu) proceeds", mod.preflight_load_gate(2.0, 2.0) is None)
check("just-over (2.01/cpu) aborts", mod.preflight_load_gate(2.01, 2.0) is not None)
# The abort reason must name the load and the override knob so it's actionable.
reason = mod.preflight_load_gate(9.7, 2.0)
check("reason names the measured load", "9.7" in reason)
check("reason names the override env", "SOAK_MAX_LOAD_PER_CPU" in reason)

print("all preflight gate tests passed")
