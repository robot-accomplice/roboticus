"""Adversarial issue registry: declarative cases linking exposed issues to
deterministic failure signatures + hand-authored adversarial variants."""
from __future__ import annotations
import json, pathlib
from dataclasses import dataclass, field
from typing import Dict, List

VALID_TIERS = {"live", "unit"}
VALID_SEVERITY = {"release_gate", "attribution_only"}

@dataclass
class Variant:
    name: str
    probe: str
    setup: List[str] = field(default_factory=list)

@dataclass
class Case:
    id: str
    issue: Dict[str, str]
    tier: str
    severity: str
    variants: Dict[str, object]
    failure_signature: List[Dict[str, object]]

def load_cases(issues_dir) -> List[Case]:
    cases: List[Case] = []
    for path in sorted(pathlib.Path(issues_dir).glob("*.json")):
        try:
            obj = json.loads(path.read_text())
        except json.JSONDecodeError as e:
            raise ValueError(f"{path.name}: invalid JSON: {e}") from e
        for key in ("id", "issue", "tier", "severity", "variants", "failureSignature"):
            if key not in obj:
                raise ValueError(f"{path.name}: missing required key {key!r}")
        if obj["tier"] not in VALID_TIERS:
            raise ValueError(f"{path.name}: invalid tier {obj['tier']!r}")
        if obj["severity"] not in VALID_SEVERITY:
            raise ValueError(f"{path.name}: invalid severity {obj['severity']!r}")
        if not isinstance(obj["issue"], dict):
            raise ValueError(f"{path.name}: 'issue' must be an object")
        if "releaseItem" not in obj["issue"]:
            raise ValueError(f"{path.name}: issue.releaseItem is required for coverage")
        for vname, vval in obj["variants"].items():
            entries = vval if isinstance(vval, list) else [vval]
            for entry in entries:
                if not isinstance(entry, dict) or "probe" not in entry:
                    raise ValueError(f"{path.name}: variant {vname!r} missing required key 'probe'")
        cases.append(Case(
            id=obj["id"], issue=obj["issue"], tier=obj["tier"],
            severity=obj["severity"], variants=obj["variants"],
            failure_signature=obj["failureSignature"],
        ))
    return cases

def expand_variants(case: Case) -> List[Variant]:
    """Flatten the variants map. A value is either a single {setup?,probe}
    object or a list of them (then the name is suffixed [i])."""
    out: List[Variant] = []
    for name, val in case.variants.items():
        items = val if isinstance(val, list) else [val]
        for i, v in enumerate(items):
            vname = name if not isinstance(val, list) else f"{name}[{i}]"
            out.append(Variant(name=vname, probe=v["probe"], setup=v.get("setup", [])))
    return out
