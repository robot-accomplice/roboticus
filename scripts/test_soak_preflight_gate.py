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

# --- memory-pressure gate ---
#
# The load gate measures CPU only, and that is not what invalidated the 2026-07-30 seed-baseline
# run: CPU load was a healthy 1.6/cpu while the host had 0.06GB free, 12.5GB compressed and swap
# 96.6% full. The local 8B's weights were evicted and re-faulted between requests, so each turn
# took ~300s instead of seconds. A 38-scenario stage would have run for hours measuring the swap
# subsystem rather than the model -- the same invalidation the load gate exists to stop, reached by
# a road it does not watch. A local-primary soak loads multi-GB weights, so the stage the operator
# made a HARD release gate is precisely the one CPU load cannot protect.

# The observed thrash must abort.
check("swap 96.6% aborts", mod.preflight_memory_gate(96.6, 50.0) is not None)
check("swap 100% aborts", mod.preflight_memory_gate(100.0, 50.0) is not None)
# A host with headroom proceeds.
check("swap 5% proceeds", mod.preflight_memory_gate(5.0, 50.0) is None)
check("swap 0% proceeds", mod.preflight_memory_gate(0.0, 50.0) is None)
# Boundary: at threshold proceeds, just over aborts.
check("at-threshold (50%) proceeds", mod.preflight_memory_gate(50.0, 50.0) is None)
check("just-over (50.1%) aborts", mod.preflight_memory_gate(50.1, 50.0) is not None)

# UNREADABLE MUST NOT PASS. A gate that silently proceeds when its own input is missing is the
# failure it exists to prevent -- absence reading as "healthy" is how an invalid run gets blessed.
check("unreadable swap aborts rather than assuming healthy",
      mod.preflight_memory_gate(None, 50.0) is not None)

# The reason must be actionable: name the measurement and the override knob.
reason = mod.preflight_memory_gate(96.6, 50.0)
check("memory reason names the measured swap", "97%" in reason or "96" in reason)
check("memory reason names the override env", "SOAK_MAX_SWAP_USED_PCT" in reason)
check("memory reason says what to do", "quiesce" in reason.lower())

# And the reader must actually be wired to a real measurement on this host.
live = mod.host_swap_used_pct()
check("host swap usage is readable as a number", isinstance(live, float))
check("host swap usage is a percentage", live is None or 0.0 <= live <= 100.0)

# WIRING. The checks above prove the gate FUNCTION works; they cannot prove main() consults it.
# An unwired gate is inert -- it passes its own tests forever while protecting nothing, which is the
# exact shape of the defects this release has been clearing all day. Assert the call site exists.
src = (pathlib.Path(__file__).parent / "run-release-soak-suite.py").read_text(encoding="utf-8")
check("main() consults the memory gate", "preflight_memory_gate(host_swap_used_pct()" in src)
check("main() still consults the load gate", "preflight_load_gate(host_load_per_cpu()" in src)
check("the memory threshold is operator-overridable", "SOAK_MAX_SWAP_USED_PCT" in src)

print("all preflight gate tests passed")
