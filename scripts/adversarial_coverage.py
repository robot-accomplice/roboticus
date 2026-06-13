"""Map adversarial registry cases to the Release Truth bug-fix corpus and report
gaps. The registry is the single source of truth for issue coverage; this makes
gaps loud instead of silent.

The raw bug-fix corpus mixes agent-behavioral fixes (probe-able by a black-box
adversarial chat harness) with infra/CI/install/platform/wire-serialization
fixes that have no chat-observable signature. testdata/adversarial/out_of_scope.json
classifies the latter WITH a justification each, so the headline metric is
behavioral coverage. Nothing is hidden: the report still prints the raw percent
and every out-of-scope id with its reason, and it errors loudly if an
out-of-scope id is stale (no longer in the corpus)."""
from __future__ import annotations
import json, glob, pathlib
from typing import Dict, List, Optional

def bugfix_ids(releases_glob: str) -> List[str]:
    """Shipped bug-fix ids across all release files. An id counts only when at
    least one occurrence has status 'complete': a bug-fix that is only ever
    deferred/planned has no shipped behavior to probe, so it is not a coverage
    gap. It re-enters the corpus automatically when it ships (status flips to
    complete). Unshipped work is tracked in roadmap.json, not hidden here."""
    complete = set()
    for f in glob.glob(releases_glob):
        d = json.loads(pathlib.Path(f).read_text())
        def walk(o):
            if isinstance(o, dict):
                if o.get("kind") == "bug-fix" and o.get("id") and o.get("status") == "complete":
                    complete.add(o["id"])
                for v in o.values():
                    walk(v)
            elif isinstance(o, list):
                for v in o:
                    walk(v)
        walk(d)
    return sorted(complete)

def load_out_of_scope(path) -> Dict[str, str]:
    p = pathlib.Path(path)
    if not p.exists():
        return {}
    return json.loads(p.read_text()).get("outOfScope", {})

def coverage(bugfixes: List[str], case_release_items: List[str],
             out_of_scope: Optional[Dict[str, str]] = None) -> Dict[str, object]:
    out_of_scope = out_of_scope or {}
    bf = set(bugfixes)
    items = set(case_release_items)

    # Stale out-of-scope ids are a loud signal: a classification that no longer
    # maps to a real corpus entry hides drift (Rule 13 — fail loud).
    stale = sorted(set(out_of_scope) - bf)

    oos = set(out_of_scope) & bf
    behavioral = bf - oos
    covered = sorted(behavioral & items)
    gaps = sorted(behavioral - items)
    raw_covered = sorted(bf & items)

    pct = round(100.0 * len(covered) / len(behavioral), 1) if behavioral else 100.0
    raw_pct = round(100.0 * len(raw_covered) / len(bf), 1) if bf else 100.0
    return {
        "behavioral_coverage_pct": pct,
        "raw_coverage_pct": raw_pct,
        "behavioral_corpus": len(behavioral),
        "covered": covered,
        "gaps": gaps,
        "out_of_scope": {k: out_of_scope[k] for k in sorted(oos)},
        "stale_out_of_scope": stale,
    }

if __name__ == "__main__":
    import sys
    sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
    import adversarial_registry as reg
    repo = pathlib.Path(__file__).resolve().parent.parent
    bf = bugfix_ids(str(repo / "docs/architext/data/releases/v*.json"))
    items = [c.issue.get("releaseItem") for c in reg.load_cases(repo / "testdata/adversarial/issues")]
    oos = load_out_of_scope(repo / "testdata/adversarial/out_of_scope.json")
    rep = coverage(bf, [i for i in items if i], oos)
    print(json.dumps(rep, indent=2))
    print(f"\nbehavioral corpus: {rep['behavioral_corpus']} "
          f"(raw {len(bf)} − {len(rep['out_of_scope'])} out-of-scope) | "
          f"covered: {len(rep['covered'])} | gaps: {len(rep['gaps'])} | "
          f"behavioral {rep['behavioral_coverage_pct']}% (raw {rep['raw_coverage_pct']}%)")
    if rep["stale_out_of_scope"]:
        print(f"\nERROR: stale out-of-scope ids (not in corpus): {rep['stale_out_of_scope']}")
        sys.exit(1)
