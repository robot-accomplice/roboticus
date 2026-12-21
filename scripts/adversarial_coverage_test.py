import math

from adversarial_coverage import coverage

def test_coverage_flags_uncovered_bugfix():
    bugfixes = ["memory-grounding-loop-robustness", "windows-stale-updater"]
    case_items = ["memory-grounding-loop-robustness"]
    rep = coverage(bugfixes, case_items)
    assert rep["covered"] == ["memory-grounding-loop-robustness"]
    assert rep["gaps"] == ["windows-stale-updater"]
    # with no out-of-scope, behavioral == raw
    assert math.isclose(rep["behavioral_coverage_pct"], 50.0)
    assert math.isclose(rep["raw_coverage_pct"], 50.0)

def test_coverage_full():
    rep = coverage(["a", "b"], ["a", "b", "extra-non-bugfix"])
    assert rep["gaps"] == []
    assert math.isclose(rep["behavioral_coverage_pct"], 100.0)

def test_coverage_empty_corpus_is_100():
    rep = coverage([], [])
    assert math.isclose(rep["behavioral_coverage_pct"], 100.0) and rep["gaps"] == []

def test_out_of_scope_excluded_from_behavioral_denominator():
    # 3 corpus, 1 covered, 1 out-of-scope -> behavioral denom is 2, covered 1 -> 50%
    bugfixes = ["behave-covered", "behave-gap", "infra-thing"]
    case_items = ["behave-covered"]
    oos = {"infra-thing": "CI infra; not agent chat."}
    rep = coverage(bugfixes, case_items, oos)
    assert rep["behavioral_corpus"] == 2
    assert rep["covered"] == ["behave-covered"]
    assert rep["gaps"] == ["behave-gap"]              # infra-thing is NOT a gap
    assert math.isclose(rep["behavioral_coverage_pct"], 50.0)
    assert math.isclose(rep["raw_coverage_pct"], round(100.0 / 3, 1))   # raw still shows the full corpus
    assert rep["out_of_scope"] == {"infra-thing": "CI infra; not agent chat."}
    assert rep["stale_out_of_scope"] == []

def test_stale_out_of_scope_is_surfaced():
    rep = coverage(["a"], ["a"], {"ghost-id": "no longer in corpus"})
    assert rep["stale_out_of_scope"] == ["ghost-id"]
