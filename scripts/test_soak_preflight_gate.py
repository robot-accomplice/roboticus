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
# The load gate measures CPU only, and CPU is not what invalidated the 2026-07-30 seed-baseline
# run: load was a healthy 1.6/cpu while the host had 0.06GB free, 12.5GB compressed and 20.4M
# cumulative swapouts. The local 8B's weights were evicted between requests -- RSS collapsed from
# 8.27GB to 0.27GB -- so each turn took ~300s instead of seconds, and a 38-scenario stage was on
# track to spend hours measuring the swap subsystem. A local-primary soak loads multi-GB weights,
# so the stage the operator made a HARD release gate is the one CPU load cannot protect.

G = mod.preflight_memory_gate  # (free_pct, swapout_rate, min_free_pct, max_swapout_rate)

# Sustained paging aborts: that IS the pathology, weights being evicted and re-faulted.
check("heavy paging aborts", G(50.0, 5000.0, 10.0, 1000.0) is not None)
check("paging just over the ceiling aborts", G(50.0, 1000.1, 10.0, 1000.0) is not None)
check("no paging on a roomy host proceeds", G(80.0, 0.0, 10.0, 1000.0) is None)
check("paging at the ceiling proceeds", G(80.0, 1000.0, 10.0, 1000.0) is None)

# A genuinely starved host aborts even if paging has not yet spiked.
check("starved host aborts", G(3.0, 0.0, 10.0, 1000.0) is not None)
check("at the free floor proceeds", G(10.0, 0.0, 10.0, 1000.0) is None)

# The measured healthy baseline on this host must PASS. A gate that cries wolf gets overridden by
# habit, which is worse than no gate -- and the DeepSeek battery passed with as little as 13.85%
# memory available, so tightness alone must not fail a working run.
check("the observed healthy host (81% free, 0 swapouts/s) proceeds", G(81.0, 0.0, 10.0, 1000.0) is None)
check("a tight but working host (13.85% avail, no paging) proceeds", G(13.85, 0.0, 10.0, 1000.0) is None)

# UNREADABLE MUST NOT PASS. A gate that proceeds when its own input is missing is the failure it
# exists to prevent: absence reading as "healthy" is how an invalid run gets blessed.
check("unreadable free pct aborts", G(None, 0.0, 10.0, 1000.0) is not None)
check("unreadable swapout rate aborts", G(50.0, None, 10.0, 1000.0) is not None)

# Reasons must be actionable.
reason = G(50.0, 5000.0, 10.0, 1000.0)
check("paging reason names the rate", "5000" in reason)
check("paging reason names its override", "SOAK_MAX_SWAPOUT_RATE" in reason)
starved = G(3.0, 0.0, 10.0, 1000.0)
check("starved reason names its override", "SOAK_MIN_FREE_MEM_PCT" in starved)
check("reasons say what to do", "quiesce" in reason.lower() and "quiesce" in starved.lower())

# The readers must be wired to real, non-sticky measurements on this host. vm.swapusage is
# deliberately NOT used: it is sticky, reading 96.6% used on a host with 7.8GB free and no paging.
#
# BOTH READERS SHELL OUT TO vm_stat, WHICH IS macOS ONLY. Asserting a float
# unconditionally passed on the operator's Mac and failed the moment this ran on a
# Linux runner, which is the first thing CI on this branch found. The reader is not
# wrong: the release soak is operator-run on macOS, and returning None off darwin is
# the correct degradation.
#
# So the assertion is platform-aware rather than relaxed. Relaxing it to "None is
# fine" everywhere would let a genuinely broken reader pass on the one platform where
# it has to work. On darwin the reading must be real; elsewhere it must be None,
# which also pins that the reader degrades rather than returning something invented.
live_free, live_rate = mod.host_memory_free_pct(), mod.host_swapout_rate(0.5)
_darwin = sys.platform == "darwin"
if _darwin:
    check("free pct is readable", isinstance(live_free, float))
    check("swapout rate is readable", isinstance(live_rate, float))
else:
    check("free pct degrades to None off darwin (vm_stat is macOS only)", live_free is None)
    check("swapout rate degrades to None off darwin", live_rate is None)
check("free pct is a percentage", live_free is None or 0.0 <= live_free <= 100.0)
check("swapout rate is non-negative", live_rate is None or live_rate >= 0.0)

# WIRING. The checks above prove the gate FUNCTION works; they cannot prove main() consults it.
# An unwired gate is inert -- it passes its own tests forever while protecting nothing.
src = (pathlib.Path(__file__).parent / "run-release-soak-suite.py").read_text(encoding="utf-8")
check("main() consults the memory gate", "preflight_memory_gate(host_memory_free_pct()" in src)
check("main() still consults the load gate", "preflight_load_gate(host_load_per_cpu()" in src)
check("both memory thresholds are operator-overridable",
      "SOAK_MIN_FREE_MEM_PCT" in src and "SOAK_MAX_SWAPOUT_RATE" in src)
# The sticky signal must be GONE, not merely unused. Matching the bare string would match the
# docstring that explains why it was rejected, so assert the removed reader by name and that
# nothing shells out to it.
check("the sticky swap-usage reader is removed", "def host_swap_used_pct" not in src)
check("nothing shells out to vm.swapusage", '"vm.swapusage"' not in src)

print("all preflight gate tests passed")
