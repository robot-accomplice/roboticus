import json
from adversarial_registry import load_cases, expand_variants

def _write(tmp_path, obj):
    d = tmp_path / "issues"; d.mkdir()
    (d / "case.json").write_text(json.dumps(obj))
    return tmp_path

def _case(**over):
    base = {
        "id": "ADV-X-001",
        "issue": {"releaseItem": "memory-single-recall-verb", "summary": "s"},
        "tier": "live", "severity": "release_gate",
        "variants": {"canonical": {"probe": "p"}, "paraphrase": [{"probe": "p2"}]},
        "failureSignature": [{"check": "must_not_contain", "value": "search_memories"}],
    }
    base.update(over); return base

def test_load_cases_parses_and_validates(tmp_path):
    cases = load_cases(_write(tmp_path, _case()) / "issues")
    assert len(cases) == 1 and cases[0].id == "ADV-X-001"
    assert cases[0].tier == "live"

def test_expand_variants_yields_canonical_plus_mutations(tmp_path):
    cases = load_cases(_write(tmp_path, _case()) / "issues")
    variants = expand_variants(cases[0])
    names = sorted(v.name for v in variants)
    assert names == ["canonical", "paraphrase[0]"]
    assert all(v.probe for v in variants)

def test_setup_turns_preserved(tmp_path):
    c = _case(variants={"canonical": {"setup": ["first turn"], "probe": "p"}})
    cases = load_cases(_write(tmp_path, c) / "issues")
    v = expand_variants(cases[0])[0]
    assert v.setup == ["first turn"] and v.probe == "p"

def test_invalid_tier_rejected(tmp_path):
    try:
        load_cases(_write(tmp_path, _case(tier="bogus")) / "issues")
        assert False, "expected ValueError"
    except ValueError:
        pass

def test_missing_release_item_rejected(tmp_path):
    try:
        load_cases(_write(tmp_path, _case(issue={"summary": "no release link"})) / "issues")
        assert False, "expected ValueError"
    except ValueError:
        pass

def test_invalid_severity_rejected(tmp_path):
    try:
        load_cases(_write(tmp_path, _case(severity="meh")) / "issues")
        assert False, "expected ValueError"
    except ValueError:
        pass

def test_missing_required_key_rejected(tmp_path):
    c = _case(); del c["failureSignature"]
    try:
        load_cases(_write(tmp_path, c) / "issues")
        assert False, "expected ValueError"
    except ValueError:
        pass

def test_variant_missing_probe_rejected(tmp_path):
    c = _case(variants={"canonical": {"setup": ["x"]}})  # no probe
    try:
        load_cases(_write(tmp_path, c) / "issues")
        assert False, "expected ValueError"
    except ValueError:
        pass
