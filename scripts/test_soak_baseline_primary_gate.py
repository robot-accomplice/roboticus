# Test the hard v1.7.0 seed-baseline gate. Run: uv run python scripts/test_soak_baseline_primary_gate.py
#
# Why this exists: KOP-93 (#326) closes only when BOTH the DeepSeek battery AND a run of the canonical
# seed baseline under its OWN configured primary are green (operator decision 2026-07-23). The
# battery structurally cannot supply the second half -- run-agent-behavior-soak.py applies
# SOAK_LOCAL_MODEL whenever it is set, REGARDLESS of SOAK_BASELINE, and the battery always
# carries it. So a green battery proved the seed CONFIG was the base and never that the
# baseline's own primary ran a single turn.
#
# That is the recurring "configured on, functionally inert" shape one level up: the suite was
# configured to measure the baseline and structurally could not. This pins the stage that closes
# it, and pins the two ways it could silently go inert again -- an override added to its env, or
# one inherited from the operator's shell.
import importlib.util
import os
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


GATE = "baseline-primary"
gate = [r for r in mod.SUITE if r.name == GATE]
check(f"the {GATE} stage exists in the release suite", len(gate) == 1)
gate = gate[0]

# It must run the behaviour battery script -- the same runner the operator's ruling names.
check("the gate runs run-agent-behavior-soak.py",
      any("run-agent-behavior-soak.py" in a for a in gate.argv))

# It must pin the canonical seed baseline explicitly, not rely on the script's default.
check("the gate pins SOAK_BASELINE=seed", gate.env.get("SOAK_BASELINE") == "seed")

# THE LOAD-BEARING ASSERTION: no model override. An override here makes the gate a second
# DeepSeek run wearing the baseline's name.
check("the gate carries no SOAK_LOCAL_MODEL override",
      not (gate.env.get("SOAK_LOCAL_MODEL") or "").strip())
check("the gate does not allow a non-local model",
      (gate.env.get("SOAK_ALLOW_NONLOCAL_MODEL") or "0").strip() == "0")

# The keys must be PRESENT-and-empty, not absent. Each runner's env is layered over
# dict(os.environ), so an absent key means a SOAK_LOCAL_MODEL exported in the operator's shell
# silently overrides the gate. Present-and-empty is what makes it unoverridable from outside.
check("the gate explicitly clears SOAK_LOCAL_MODEL rather than omitting it",
      "SOAK_LOCAL_MODEL" in gate.env)
check("the gate explicitly clears SOAK_ALLOW_NONLOCAL_MODEL rather than omitting it",
      "SOAK_ALLOW_NONLOCAL_MODEL" in gate.env)

# Prove the clear actually survives the layering the suite performs, with a hostile parent env.
hostile = dict(os.environ)
hostile["SOAK_LOCAL_MODEL"] = "deepseek/deepseek-v4-flash"
hostile["SOAK_ALLOW_NONLOCAL_MODEL"] = "1"
effective = dict(hostile)
effective.update(gate.env)  # exactly what run() does before run_one()
check("a shell-exported override does not reach the gate",
      not effective["SOAK_LOCAL_MODEL"].strip())
check("a shell-exported non-local allowance does not reach the gate",
      effective["SOAK_ALLOW_NONLOCAL_MODEL"].strip() == "0")

# It must be gating: a failure here fails the suite. A tier is not a licence to ship a failure.
check("the gate fails the suite when it fails", gate.gate_on_resolution is True)

# The seed baseline must declare a LOCAL primary with no cloud fallbacks, or "its own primary"
# would still be a cloud route and the gate would prove nothing about the shipping local path.
seed = mod.seed_baseline_model_identity()
check("the seed baseline declares a primary", bool(seed.get("configured_primary")))
check("the seed baseline's primary is a bundled local host route",
      seed["configured_primary"].startswith("bundled-"))
check("the seed baseline has no cloud fallbacks to hide behind",
      not seed.get("configured_fallbacks"))
check("the seed baseline pins its GGUF by sha256", bool(seed.get("pinned_gguf_sha256")))

# The scorecard row must NAME the model, not say "instance-default". The instance config is not
# what serves a seed-baseline turn, and an unattributable green row is what let the override go
# unnoticed for as long as it did.
route = mod.runner_model_route(gate)
check("the gate's recorded route names the seed baseline's primary",
      seed["configured_primary"] in route)
check("the gate's recorded route is not the unattributed default",
      route != "instance-default")

# And the cloud battery must still be reported as its OWN route: this change must not smear the
# seed attribution onto rows that never touched the baseline.
#
# Asserted against mod.CLOUD_MODEL, not a provider literal. The route is a credit/availability
# decision (deepseek and moonshot/kimi both serve it) and this check is about ATTRIBUTION, not about
# which provider is configured today -- pinning the literal made a provider switch look like an
# attribution regression, which is the same stale-literal defect the suite itself was carrying.
battery = [r for r in mod.SUITE if r.name == "battery"][0]
check("the battery still reports its own explicit cloud route",
      mod.runner_model_route(battery) == mod.CLOUD_MODEL and "/" in mod.CLOUD_MODEL)

# The scorecard must not put a single model at the top of a suite that measures two. Before the
# gate stage existed the header was true; adding a stage that runs a different primary made it a
# misleading headline over the release's central artifact, which is believed harder than a row.
src = (pathlib.Path(__file__).parent / "run-release-soak-suite.py").read_text(encoding="utf-8")
check("the scorecard records the seed-baseline identity alongside the instance identity",
      '"seed_baseline_model_identity": seed_identity,' in src)
check("the header no longer claims one model under test for the whole suite",
      "model under test:" not in src)

# The seed path is overridable for experiments (SOAK_BASELINE_SEED). The hard KOP-93 (#326) gate must never
# be retargetable that way, or an "experiment" could silently redefine what the release measured.
check("the suite does not set SOAK_BASELINE_SEED", "SOAK_BASELINE_SEED" not in src)
check("the gate stage does not carry a seed override", "SOAK_BASELINE_SEED" not in str(gate.env))

print("\nall baseline-primary gate checks passed")
