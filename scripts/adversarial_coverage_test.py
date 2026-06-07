from adversarial_coverage import coverage

def test_coverage_flags_uncovered_bugfix():
    bugfixes = ["memory-grounding-loop-robustness", "windows-stale-updater"]
    case_items = ["memory-grounding-loop-robustness"]
    rep = coverage(bugfixes, case_items)
    assert rep["covered"] == ["memory-grounding-loop-robustness"]
    assert rep["gaps"] == ["windows-stale-updater"]
    assert rep["coverage_pct"] == 50.0

def test_coverage_full():
    rep = coverage(["a", "b"], ["a", "b", "extra-non-bugfix"])
    assert rep["gaps"] == []
    assert rep["coverage_pct"] == 100.0

def test_coverage_empty_corpus_is_100():
    rep = coverage([], [])
    assert rep["coverage_pct"] == 100.0 and rep["gaps"] == []
