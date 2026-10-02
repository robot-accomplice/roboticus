"""SOAK_SCENARIOS_FIRST runs the named scenarios first and changes nothing else.

Run: `uv run python scripts/test_soak_scenarios_first.py`.

Why: baseline-primary is the long pole of the release suite (3 to 4 hours on the 3B). After a fix,
the scenarios that failed last time are the ones whose result decides whether another iteration is
needed, and in definition order they can run hours in. Running them first gives that answer early
without running anything twice. It must not change the scenario SET: an explicit SOAK_SCENARIOS
filter overrides the default exclusions (targeted-only and strong-model scenarios), and a reordering
that changed coverage would be a different test.
"""
import importlib.util
import os
import pathlib


def load(env):
    for key in ("SOAK_SCENARIOS", "SOAK_SCENARIOS_FIRST"):
        os.environ.pop(key, None)
    os.environ.update(env)
    spec = importlib.util.spec_from_file_location(
        "agent_behavior_soak", pathlib.Path(__file__).with_name("run-agent-behavior-soak.py"))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def main() -> int:
    failures = []
    default = [s.name for s in load({}).selected_scenarios()]
    first = ["long_mixed_topic_continuity", "correction_semantics"]
    reordered = [s.name for s in load({"SOAK_SCENARIOS_FIRST": ",".join(first)}).selected_scenarios()]
    if reordered[:2] != first:
        failures.append(f"the named scenarios must run first, got {reordered[:3]}")
    if sorted(reordered) != sorted(default) or len(reordered) != len(default):
        failures.append("reordering must keep exactly the default scenario set")
    rest = [n for n in default if n not in first]
    if reordered[2:] != rest:
        failures.append("the remaining scenarios must keep their default order")
    try:
        load({"SOAK_SCENARIOS_FIRST": "no_such_scenario"}).selected_scenarios()
        failures.append("an unknown name must be refused, not ignored")
    except RuntimeError:
        pass
    for f in failures:
        print("FAIL", f)
    if not failures:
        print("all scenarios-first checks passed")
    return 1 if failures else 0


if __name__ == "__main__":
    raise SystemExit(main())
