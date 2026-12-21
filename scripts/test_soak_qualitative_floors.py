# Test that a per-model floor cannot be lowered without recording why, and that today nothing is.
# Run: uv run python scripts/test_soak_qualitative_floors.py
#
# Why this exists: MIN_PASSING_QUALITATIVE_SCORE was one global 60.0 applied to every slice on every
# route, while the suite deliberately routes two different model classes: a cloud strong model and
# the seed baseline's small local model. A slice's qualitative score measures the PAIR, framework and
# model, so holding a 3B to a 30B's bar records a model difference as a framework regression. That is
# what happened on 2026-09-23, when baseline-primary's two failing slices both scored 5.0 against a
# floor set for a model it was not running.
#
# The mechanism must not become the dial it was meant to replace. Two properties are pinned here:
#
#   1. It ships INERT. Every slice is judged at the default today, so making per-model floors
#      possible loosened nothing by itself. A mechanism that arrives pre-loaded with exemptions is
#      indistinguishable from waiving the gate.
#   2. Any override pays an ENTRY FEE: a reason and the evidence that measured it. This project
#      already refuses the alternative in slop_ratchets_test.go, "lowering a number without doing
#      the work is a lie in the same commit that claims progress". An unjustified floor is that lie
#      with a config file in front of it.

import importlib.util
import math
import pathlib
import sys

_spec = importlib.util.spec_from_file_location(
    "soak", pathlib.Path(__file__).parent / "run-agent-behavior-soak.py")
mod = importlib.util.module_from_spec(_spec)
sys.modules["soak"] = mod
try:
    _spec.loader.exec_module(mod)
except SystemExit:
    pass


def check(name, cond):
    print(("PASS" if cond else "FAIL"), name)
    assert cond, name


check("the default floor is still the historical 60.0", math.isclose(mod.DEFAULT_QUALITATIVE_FLOOR, 60.0))
check("both routed model classes are declared",
      set(mod.QUALITATIVE_FLOOR_OVERRIDES) == {"strong", "baseline"})

# 1. INERT ON ARRIVAL.
declared = sum(len(v) for v in mod.QUALITATIVE_FLOOR_OVERRIDES.values())
check("no override is declared yet, so nothing was loosened by adding the mechanism",
      declared == 0)
floor, reason, evidence = mod.qualitative_floor_for("model_sensitivity", "high")
check("an unlisted slice falls back to the default", math.isclose(floor, mod.DEFAULT_QUALITATIVE_FLOOR))
check("and reports no justification, because it needs none", reason == "" and evidence == "")

# 2. THE ENTRY FEE. The real table is empty today, so a loop over it would assert nothing: a
#    check with no data is decoration, and it would stay green through any rule regression. The
#    rule is therefore extracted and proven against SYNTHETIC tables, the same way ci.yml proves
#    its prose gates can fail, then applied to the real one.
def override_violations(table_by_class):
    """Every reason an override table is not allowed to ship. Empty list means acceptable."""
    bad = []
    for model_class, table in table_by_class.items():
        for key, override in table.items():
            where = f"{model_class}:{key[0]}={key[1]}"
            if not str(override.reason).strip():
                bad.append(f"{where} states no reason")
            if not str(override.evidence).strip():
                bad.append(f"{where} cites no measurement")
            if not 0.0 <= float(override.value) <= 100.0:
                bad.append(f"{where} is not a real score")
            # The STRONG class is the reference bar. Lowering it relaxes the gate for the most
            # capable model in the concert, which no model-difference argument can justify.
            if model_class == "strong" and float(override.value) < mod.DEFAULT_QUALITATIVE_FLOOR:
                bad.append(f"{where} lowers the reference bar")
    return bad

F = mod.QualitativeFloor
check("an override with no reason is rejected",
      override_violations({"baseline": {("a", "b"): F(40.0, "", "run X")}}) != [])
check("an override citing no measurement is rejected",
      override_violations({"baseline": {("a", "b"): F(40.0, "small model", "")}}) != [])
check("lowering the strong reference bar is rejected",
      override_violations({"strong": {("a", "b"): F(40.0, "reason", "run X")}}) != [])
check("a nonsense score is rejected",
      override_violations({"baseline": {("a", "b"): F(-1.0, "reason", "run X")}}) != [])
check("a fully justified baseline override is accepted",
      override_violations({"baseline": {("a", "b"): F(40.0, "3B cannot frame a sitrep", "soak 2026-09-23")}}) == [])
check("raising the strong bar is allowed",
      override_violations({"strong": {("a", "b"): F(80.0, "reason", "run X")}}) == [])

# And the rule governs whatever is actually declared, now and later.
check("the shipped override table satisfies the rule",
      override_violations(mod.QUALITATIVE_FLOOR_OVERRIDES) == [])

# The route must actually select a class, or every override is dead config.
check("the active model class is one of the declared classes",
      mod.active_model_class() in mod.QUALITATIVE_FLOOR_OVERRIDES)

print("\nall qualitative-floor checks passed")
