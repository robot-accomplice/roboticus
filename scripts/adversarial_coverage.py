"""Map adversarial registry cases to the Release Truth bug-fix corpus and report
gaps. The registry is the single source of truth for issue coverage; this makes
gaps loud instead of silent."""
from __future__ import annotations
import json, glob, pathlib
from typing import Dict, List

def bugfix_ids(releases_glob: str) -> List[str]:
    ids: List[str] = []
    for f in glob.glob(releases_glob):
        d = json.loads(pathlib.Path(f).read_text())
        def walk(o):
            if isinstance(o, dict):
                if o.get("kind") == "bug-fix" and o.get("id"):
                    ids.append(o["id"])
                for v in o.values():
                    walk(v)
            elif isinstance(o, list):
                for v in o:
                    walk(v)
        walk(d)
    return sorted(set(ids))

def coverage(bugfixes: List[str], case_release_items: List[str]) -> Dict[str, object]:
    bf = set(bugfixes)
    items = set(case_release_items)
    covered = sorted(bf & items)
    gaps = sorted(bf - items)
    pct = round(100.0 * len(covered) / len(bf), 1) if bf else 100.0
    return {"covered": covered, "gaps": gaps, "coverage_pct": pct}

if __name__ == "__main__":
    import sys
    sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
    import adversarial_registry as reg
    repo = pathlib.Path(__file__).resolve().parent.parent
    bf = bugfix_ids(str(repo / "docs/architext/data/releases/v*.json"))
    items = [c.issue.get("releaseItem") for c in reg.load_cases(repo / "testdata/adversarial/issues")]
    rep = coverage(bf, [i for i in items if i])
    print(json.dumps(rep, indent=2))
    print(f"\nbug-fix corpus: {len(bf)} | covered: {len(rep['covered'])} | gaps: {len(rep['gaps'])} | {rep['coverage_pct']}%")
