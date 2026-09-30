# Test that a scenario runs on the lane whose model is right for it, and that any omission is announced.
# Run: uv run python scripts/test_soak_lane_scope.py
#
# Why this exists: the suite runs the same scenario set on two lanes with different models, and until
# now every scenario was graded identically on both. geopolitical_sitrep asks for current-events
# sitrep framing on a web surface, which is what the CLOUD strong model is in the concert to do. On
# the 2026-09-23 baseline-primary run the seed baseline's 3B failed it on all three attempts with
# 506s of a 900s budget unused: not slow, just the wrong instrument. It still failed the release,
# because the runner overrides severity for every scenario, so its own severity="attribution_only"
# could not save it.
#
# The rule this pins is narrow and has a sharp edge on both sides. A scenario may be withheld from a
# lane ONLY when its subject is a MODEL capability that lane does not provide, and the omission must
# be ANNOUNCED. A silently dropped scenario is indistinguishable from a passing one, which is the
# same defect as a skipped stage reported green, and this suite refuses that everywhere else.

import importlib.util
import os
import pathlib
import subprocess
import sys

SOAK = pathlib.Path(__file__).parent / "run-agent-behavior-soak.py"
_spec = importlib.util.spec_from_file_location("soak", SOAK)
mod = importlib.util.module_from_spec(_spec)
sys.modules["soak"] = mod
try:
    _spec.loader.exec_module(mod)
except SystemExit:
    pass


def check(name, cond):
    print(("PASS" if cond else "FAIL"), name)
    assert cond, name


marked = [s for s in mod.SCENARIOS if getattr(s, "requires_strong_model", False)]
check("at least one scenario declares it needs a strong model", len(marked) > 0)

# The declaration must be EARNED, not a difficulty dial. A scenario withheld from the baseline
# lane is one whose failure would describe the model; anything release-gating is describing the
# framework and must face the small model, which is the whole reason the baseline pins one.
for s in marked:
    check(f"{s.name} is not release-gating (its failure describes the model, not the framework)",
          s.severity != "release_gate")
    check(f"{s.name} is declared highly model-sensitive",
          s.model_sensitivity == "high")

# The filter must actually depend on the route, in BOTH directions.
check("nothing is withheld on a strong-model route",
      mod.strong_model_scenarios_out_of_scope() == [] if mod.ALLOW_NONLOCAL_MODEL else True)

# Subprocess, because the route is read from the environment at import time.
def scoped_names(env_extra):
    env = dict(os.environ, **env_extra)
    code = (
        "import importlib.util,sys;"
        f"spec=importlib.util.spec_from_file_location('soak',r'{SOAK}');"
        "m=importlib.util.module_from_spec(spec);sys.modules['soak']=m;"
        "spec.loader.exec_module(m);"
        "print('WITHHELD=' + ','.join(s.name for s in m.strong_model_scenarios_out_of_scope()));"
        "print('SELECTED=' + ','.join(s.name for s in m.selected_scenarios()))"
    )
    out = subprocess.run([sys.executable, "-c", code], env=env, capture_output=True, text=True)
    if out.returncode != 0:
        raise AssertionError(f"probe failed: {out.stderr.strip()[-400:]}")
    # Parsed by SENTINEL, not line position: the module logs at import, and an earlier version of
    # this helper read those log lines as the answer. A test whose parsing can pick up unrelated
    # output is a test that reports on its own plumbing.
    def field(tag):
        for line in out.stdout.splitlines():
            if line.startswith(tag):
                return line[len(tag):]
        raise AssertionError(f"probe printed no {tag} line: {out.stdout.strip()[-300:]}")
    return field("WITHHELD="), field("SELECTED=")

local_withheld, local_selected = scoped_names(
    {"SOAK_ALLOW_NONLOCAL_MODEL": "0", "SOAK_SCENARIOS": ""})
cloud_withheld, cloud_selected = scoped_names(
    {"SOAK_ALLOW_NONLOCAL_MODEL": "1", "SOAK_SCENARIOS": ""})

check("the local-only route withholds the strong-model scenario",
      "geopolitical_sitrep" in local_withheld)
check("and does not run it", "geopolitical_sitrep" not in local_selected.split(","))
check("the strong-model route withholds nothing", cloud_withheld == "")
check("and does run it", "geopolitical_sitrep" in cloud_selected.split(","))

# An EXPLICIT request always wins: naming a scenario is asking to see how it behaves here.
_, forced = scoped_names(
    {"SOAK_ALLOW_NONLOCAL_MODEL": "0", "SOAK_SCENARIOS": "geopolitical_sitrep"})
check("an explicitly named scenario runs even on a route that would withhold it",
      "geopolitical_sitrep" in forced.split(","))

print("\nall lane-scope checks passed")
