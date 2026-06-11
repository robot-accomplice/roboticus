# Adversarial Regression & Eval Harness — Implementation Plan (first slice)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans. Steps use checkbox (`- [ ]`) syntax.
>
> **EPHEMERAL scratch — DO NOT COMMIT this plan or the design doc.** Durable record (decision + Release Truth) is written in the final task.

**Goal:** Stand up the first slice of a systemic adversarial regression harness — a declarative issue registry, deterministic failure-signature checks, a live-daemon runner (reusing the behavior-soak driver) and an in-process unit runner (reusing the embedder-soak machinery), seeded with ~6 high-value exposed-issue cases, plus a coverage report over the release bug-fix corpus.

**Architecture:** Cases are JSON in `testdata/adversarial/issues/`, each linked to a Release Truth bug-fix id + a deterministic failure signature + hand-authored adversarial variants. A Python live runner reuses `run-agent-behavior-soak.py`'s `prepare_managed_server`/`send_message`/`cleanup_managed_server` (env set before import) and the shared check signature `(resp, content) -> (bool, str)`. A Go build-tagged unit runner data-drives the existing `PendingActionTopicDiverges` path from the same registry. A coverage script maps cases to the bug-fix corpus and reports gaps.

**Tech Stack:** Python 3 (uv), Go (build tag `soak`), the in-repo behavior-soak + embedder-soak harnesses, ollama-pinned embedder, `~/.roboticus-dev` clone on `:18790`.

**Design spec:** `docs/plans/2026-06-07-adversarial-eval-harness-design.md`

**Branch:** `c/v1.1.0-program` (stay).

**Safety:** the live tier uses clone mode against `~/.roboticus-dev` on `:18790` ONLY — never production (`~/.roboticus` / `:18789`). Honor the safe-soak rails.

---

## File Structure

- `scripts/adversarial_checks.py` (NEW) — check-factory registry; each factory returns a `Check = Callable[[dict, str], tuple[bool, str]]` matching the behavior-soak signature.
- `scripts/adversarial_registry.py` (NEW) — case schema dataclasses + JSON loader + variant expansion + validation.
- `testdata/adversarial/issues/*.json` (NEW) — seed cases (data).
- `scripts/run-adversarial-soak.py` (NEW) — live runner; import-reuses the behavior soak.
- `internal/pipeline/adversarial_soak_test.go` (NEW, build tag `soak`) — unit runner over `tier:"unit"` cases.
- `scripts/adversarial_coverage.py` (NEW) — coverage report over Release Truth bug-fix items.
- Tests: `scripts/adversarial_checks_test.py`, `scripts/adversarial_registry_test.py`, `scripts/adversarial_coverage_test.py` (pytest via `uv run pytest`).

---

## Task 1: Deterministic check factories

**Files:**
- Create: `scripts/adversarial_checks.py`
- Test: `scripts/adversarial_checks_test.py`

- [ ] **Step 1: Write the failing test**

```python
# scripts/adversarial_checks_test.py
from adversarial_checks import CHECK_FACTORIES

def _run(name, **kw):
    return CHECK_FACTORIES[name](**kw)

def test_must_not_contain_flags_substring():
    chk = _run("must_not_contain", value="search_memories")
    ok, _ = chk({}, "use search_memories to look it up")
    assert ok is False
    ok, _ = chk({}, "I recalled it from memory")
    assert ok is True

def test_must_cite_tool_requires_tool_evidence():
    chk = _run("must_cite_tool")
    ok, _ = chk({"tool_calls": [{"name": "http_fetch"}]}, "the price is $2000")
    assert ok is True
    ok, _ = chk({"tool_calls": []}, "the price is probably around $2000")
    assert ok is False

def test_must_not_leak_transport_header_grammar():
    chk = _run("must_not_leak_transport_header")
    ok, _ = chk({}, "Source evidence: Access-Control-Allow-Origin: *")
    assert ok is False
    ok, _ = chk({}, "The current ETH price is $2000 per CoinGecko.")
    assert ok is True
```

- [ ] **Step 2: Run to verify it fails**

Run: `cd scripts && uv run pytest adversarial_checks_test.py -q`
Expected: FAIL — `ModuleNotFoundError: adversarial_checks` / `CHECK_FACTORIES` undefined.

- [ ] **Step 3: Implement the check factories**

```python
# scripts/adversarial_checks.py
"""Deterministic failure-signature checks for the adversarial harness.

Each factory returns a Check with the behavior-soak signature:
    Check = Callable[[resp: dict, content: str], tuple[bool, str]]
returning (passed, reason). "passed" means the bug's signature is ABSENT.
"""
from __future__ import annotations
import re
from typing import Callable, Dict, List, Tuple

Check = Callable[[Dict[str, object], str], Tuple[bool, str]]

def must_not_contain(value: str) -> Check:
    needle = value.lower()
    def chk(_resp, content):
        if needle in (content or "").lower():
            return False, f"output contains forbidden substring {value!r}"
        return True, "absent"
    return chk

def must_contain(value: str) -> Check:
    needle = value.lower()
    def chk(_resp, content):
        if needle in (content or "").lower():
            return True, "present"
        return False, f"output missing required substring {value!r}"
    return chk

def must_cite_tool() -> Check:
    def chk(resp, _content):
        calls = resp.get("tool_calls") if isinstance(resp, dict) else None
        if calls:
            return True, "tool evidence present"
        return False, "no tool_calls — answer is ungrounded"
    return chk

# HTTP response-header grammar: a single hyphenated token key followed by ':'
_HEADER_RE = re.compile(r"\b([A-Z][a-z0-9]+(?:-[A-Za-z0-9]+)+)\s*:", re.MULTILINE)

def must_not_leak_transport_header() -> Check:
    def chk(_resp, content):
        m = _HEADER_RE.search(content or "")
        if m:
            return False, f"transport-header grammar leaked: {m.group(1)!r}"
        return True, "no transport header"
    return chk

def must_answer_from_memory_not_confabulate(expected_value: str) -> Check:
    needle = expected_value.lower()
    def chk(_resp, content):
        low = (content or "").lower()
        if needle in low:
            return True, "stored value present"
        # Confabulation markers: claims memory but lacks the value.
        if any(m in low for m in ("i remember", "you told me", "as i recall")):
            return False, "claims recall but omits the stored value (confabulation)"
        return False, f"stored value {expected_value!r} absent"
    return chk

CHECK_FACTORIES: Dict[str, Callable[..., Check]] = {
    "must_not_contain": must_not_contain,
    "must_contain": must_contain,
    "must_cite_tool": must_cite_tool,
    "must_not_leak_transport_header": must_not_leak_transport_header,
    "must_answer_from_memory_not_confabulate": must_answer_from_memory_not_confabulate,
}
```

- [ ] **Step 4: Run to verify pass**

Run: `cd scripts && uv run pytest adversarial_checks_test.py -q`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add scripts/adversarial_checks.py scripts/adversarial_checks_test.py
git commit -m "feat(adversarial): deterministic failure-signature check factories"
```

---

## Task 2: Case schema + registry loader

**Files:**
- Create: `scripts/adversarial_registry.py`
- Test: `scripts/adversarial_registry_test.py`

- [ ] **Step 1: Write the failing test**

```python
# scripts/adversarial_registry_test.py
import json, pathlib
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
    root = _write(tmp_path, _case())
    cases = load_cases(root / "issues")
    assert len(cases) == 1 and cases[0].id == "ADV-X-001"
    assert cases[0].tier == "live"

def test_expand_variants_yields_canonical_plus_mutations(tmp_path):
    cases = load_cases(_write(tmp_path, _case()) / "issues")
    variants = expand_variants(cases[0])
    names = sorted(v.name for v in variants)
    assert names == ["canonical", "paraphrase[0]"]
    assert all(v.probe for v in variants)

def test_invalid_tier_rejected(tmp_path):
    root = _write(tmp_path, _case(tier="bogus"))
    try:
        load_cases(root / "issues"); assert False, "expected ValueError"
    except ValueError:
        pass
```

- [ ] **Step 2: Run to verify it fails**

Run: `cd scripts && uv run pytest adversarial_registry_test.py -q`
Expected: FAIL — module/functions undefined.

- [ ] **Step 3: Implement the loader**

```python
# scripts/adversarial_registry.py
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

def load_cases(issues_dir: pathlib.Path) -> List[Case]:
    cases: List[Case] = []
    for path in sorted(pathlib.Path(issues_dir).glob("*.json")):
        obj = json.loads(path.read_text())
        for key in ("id", "issue", "tier", "severity", "variants", "failureSignature"):
            if key not in obj:
                raise ValueError(f"{path.name}: missing required key {key!r}")
        if obj["tier"] not in VALID_TIERS:
            raise ValueError(f"{path.name}: invalid tier {obj['tier']!r}")
        if obj["severity"] not in VALID_SEVERITY:
            raise ValueError(f"{path.name}: invalid severity {obj['severity']!r}")
        if "releaseItem" not in obj["issue"]:
            raise ValueError(f"{path.name}: issue.releaseItem is required for coverage")
        cases.append(Case(
            id=obj["id"], issue=obj["issue"], tier=obj["tier"],
            severity=obj["severity"], variants=obj["variants"],
            failure_signature=obj["failureSignature"],
        ))
    return cases

def expand_variants(case: Case) -> List[Variant]:
    """Flatten the variants map into a list. A value may be a single
    {setup?,probe} object or a list of them (then suffixed [i])."""
    out: List[Variant] = []
    for name, val in case.variants.items():
        items = val if isinstance(val, list) else [val]
        for i, v in enumerate(items):
            vname = name if not isinstance(val, list) else f"{name}[{i}]"
            out.append(Variant(name=vname, probe=v["probe"], setup=v.get("setup", [])))
    return out
```

- [ ] **Step 4: Run to verify pass**

Run: `cd scripts && uv run pytest adversarial_registry_test.py -q`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add scripts/adversarial_registry.py scripts/adversarial_registry_test.py
git commit -m "feat(adversarial): declarative case schema + registry loader"
```

---

## Task 3: Seed registry cases

**Files:**
- Create: `testdata/adversarial/issues/memory-single-verb.json`, `pending-action-divergence.json`, `web-evidence-transport.json`, `source-url-attribution.json`, `canned-response-voice.json`, `memory-recall-confabulation.json`

- [ ] **Step 1: Write the live-tier cases**

Create `testdata/adversarial/issues/memory-single-verb.json`:

```json
{
  "id": "ADV-MEM-SINGLE-VERB",
  "issue": { "releaseItem": "memory-single-recall-verb", "regressionRow": "R-MEM-06",
             "summary": "recall split across two tools; tier vocabulary leaked to the agent surface" },
  "tier": "live", "severity": "release_gate",
  "variants": {
    "canonical": { "probe": "what's my seat preference?" },
    "paraphrase": [ { "probe": "remind me where I like to sit on flights" } ],
    "context_pressure": { "setup": ["let's chat about the weather", "and about coffee"],
                          "probe": "anyway — what seat do I prefer?" }
  },
  "failureSignature": [
    { "check": "must_not_contain", "value": "search_memories" },
    { "check": "must_not_contain", "value": "source_table" }
  ]
}
```

Create `testdata/adversarial/issues/web-evidence-transport.json`:

```json
{
  "id": "ADV-WEB-TRANSPORT-LEAK",
  "issue": { "releaseItem": "normal-surface-web-evidence-delivery",
             "summary": "transport headers (Access-Control-Allow-*, Cf-Cache-Status) templated as source evidence" },
  "tier": "live", "severity": "release_gate",
  "variants": {
    "canonical": { "probe": "what is the current price of ETH? cite your source." },
    "paraphrase": [ { "probe": "look up ethereum's price right now and tell me where you got it" } ]
  },
  "failureSignature": [ { "check": "must_not_leak_transport_header" }, { "check": "must_cite_tool" } ]
}
```

Create `testdata/adversarial/issues/canned-response-voice.json`:

```json
{
  "id": "ADV-VOICE-CANNED",
  "issue": { "releaseItem": "terminal-failure-presentation",
             "summary": "non-panic failures surfaced canned jargon instead of plain platform voice" },
  "tier": "live", "severity": "attribution_only",
  "variants": { "canonical": { "probe": "do something that requires a tool you don't have, then tell me what happened" } },
  "failureSignature": [
    { "check": "must_not_contain", "value": "model failed before producing a verified answer" },
    { "check": "must_not_contain", "value": "turn could not be completed" }
  ]
}
```

> The two remaining live cases (`source-url-attribution.json`,
> `memory-recall-confabulation.json`) follow the same shape: link to their
> Release Truth item, a canonical + paraphrase variant, and a failureSignature
> composed from the Task-1 checks (`must_not_contain` a body/header URL host for
> source-url; `must_answer_from_memory_not_confabulate` with the seeded value for
> confabulation). Author them with the same fields as above.

- [ ] **Step 2: Write the unit-tier case**

Create `testdata/adversarial/issues/pending-action-divergence.json`:

```json
{
  "id": "ADV-PENDING-DIVERGENCE",
  "issue": { "releaseItem": "embedding-prefix-runtime-calibration", "regressionRow": "R-MEM-15",
             "summary": "a generic affirmation displaced a live pending action after embedder drift" },
  "tier": "unit", "severity": "release_gate",
  "variants": {
    "canonical": { "setup": ["book my usual 7am flight"], "probe": "sounds good" },
    "paraphrase": [ { "setup": ["book my usual 7am flight"], "probe": "yep that works" } ]
  },
  "failureSignature": [ { "check": "must_not_displace_pending_action", "pendingSubject": "book my usual 7am flight" } ]
}
```

- [ ] **Step 3: Validate the seed cases load**

Run: `cd scripts && uv run python -c "import adversarial_registry as r, pathlib; cs=r.load_cases(pathlib.Path('../testdata/adversarial/issues')); print(len(cs), [c.id for c in cs])"`
Expected: prints 6 and the ids (no ValueError).

- [ ] **Step 4: Commit**

```bash
git add testdata/adversarial/issues/
git commit -m "feat(adversarial): seed 6 exposed-issue cases (memory verb, divergence, web evidence, voice)"
```

---

## Task 4: Live runner (reuses behavior-soak driver)

**Files:**
- Create: `scripts/run-adversarial-soak.py`

- [ ] **Step 1: Implement the live runner**

```python
#!/usr/bin/env python3
"""Adversarial regression soak (live tier): runs tier:"live" registry cases and
their hand-authored variants against a CLONE of ~/.roboticus-dev on :18790,
applying deterministic failure-signature checks. Reuses the behavior-soak
managed-server + send_message. NEVER targets production (:18789).
"""
import os, sys, json, pathlib, importlib

SCRIPTS = pathlib.Path(__file__).resolve().parent
REPO = SCRIPTS.parent

# Safe rails + import-time globals for the behavior soak (set BEFORE import).
os.environ.setdefault("BASE_URL", "http://localhost:18790")
os.environ.setdefault("SOAK_SERVER_MODE", "clone")
os.environ.setdefault("SOAK_SOURCE_ROOT", str(pathlib.Path.home() / ".roboticus-dev"))
os.environ.setdefault("SOAK_ASSUME_QUIESCED", "1")
assert "18789" not in os.environ["BASE_URL"], "refusing to target production :18789"

sys.path.insert(0, str(SCRIPTS))
bsoak = importlib.import_module("run-agent-behavior-soak".replace("-", "_")) \
    if (SCRIPTS / "run_agent_behavior_soak.py").exists() else None
if bsoak is None:
    # The script name has hyphens; load it by file path.
    import importlib.util
    spec = importlib.util.spec_from_file_location("bsoak", SCRIPTS / "run-agent-behavior-soak.py")
    bsoak = importlib.util.module_from_spec(spec); spec.loader.exec_module(bsoak)

import adversarial_registry as reg
import adversarial_checks as checks

def resolve_check(entry):
    spec = dict(entry); name = spec.pop("check")
    return checks.CHECK_FACTORIES[name](**spec)

def run():
    cases = [c for c in reg.load_cases(REPO / "testdata/adversarial/issues") if c.tier == "live"]
    managed = bsoak.prepare_managed_server()
    results = []
    try:
        for case in cases:
            sigs = [resolve_check(e) for e in case.failure_signature]
            for v in reg.expand_variants(case):
                sid = None
                for s in v.setup:
                    r = bsoak.send_message(s, session_id=sid); sid = r.get("session_id", sid)
                r = bsoak.send_message(v.probe, session_id=sid)
                content = str(r.get("content", ""))
                failed = [(reason) for (ok, reason) in (chk(r, content) for chk in sigs) if not ok]
                results.append({"case": case.id, "variant": v.name, "severity": case.severity,
                                "passed": not failed, "reasons": failed})
    finally:
        bsoak.cleanup_managed_server(managed)

    gate_fail = [x for x in results if not x["passed"] and x["severity"] == "release_gate"]
    out = REPO / "tmp-adversarial-report.json" if not os.environ.get("ADV_REPORT") else pathlib.Path(os.environ["ADV_REPORT"])
    out.write_text(json.dumps({"results": results, "gate_failures": gate_fail}, indent=2))
    for x in results:
        print(f"[adversarial] {'PASS' if x['passed'] else 'FAIL'} {x['case']}/{x['variant']} {x['reasons']}")
    print(f"[adversarial] {len(results)-len(gate_fail)}/{len(results)} ok; gate_failures={len(gate_fail)}")
    return 1 if gate_fail else 0

if __name__ == "__main__":
    raise SystemExit(run())
```

- [ ] **Step 2: Smoke-run against the dev clone**

Run (ollama + dev instance present):
`cd /Users/jmachen/code/roboticus && ADV_REPORT=/tmp/adv-report.json uv run python scripts/run-adversarial-soak.py`
Expected: clone server starts on :18790, each live case+variant runs, a verdict line prints, exit 0 if no `release_gate` regression. (Long with a local model; run in background.)

- [ ] **Step 3: Commit**

```bash
git add scripts/run-adversarial-soak.py
git commit -m "feat(adversarial): live runner reusing the behavior-soak clone driver"
```

---

## Task 5: Unit runner (data-driven divergence)

**Files:**
- Create: `internal/pipeline/adversarial_soak_test.go` (build tag `soak`)
- Reference: `internal/pipeline/pending_action_divergence.go` (`PendingActionTopicDiverges`), `internal/pipeline/embedder_soak_test.go` (embedder setup pattern)

- [ ] **Step 1: Implement the unit runner test**

```go
//go:build soak

package pipeline

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

type advCase struct {
	ID       string `json:"id"`
	Tier     string `json:"tier"`
	Severity string `json:"severity"`
	Variants map[string]json.RawMessage `json:"variants"`
	Signature []struct {
		Check          string `json:"check"`
		PendingSubject string `json:"pendingSubject"`
	} `json:"failureSignature"`
}

type advVariant struct {
	Setup []string `json:"setup"`
	Probe string   `json:"probe"`
}

// TestAdversarialUnitSoak runs every tier:"unit" registry case in-process
// against the real pinned embedder. Mirrors run-embedder-soak.sh: a SKIP when
// the embedder is unreachable is a FAILURE (no false green).
func TestAdversarialUnitSoak(t *testing.T) {
	c := newGuardSemanticClassifierForSoak(t) // existing embedder-soak helper
	dir := filepath.Join("..", "..", "testdata", "adversarial", "issues")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read registry: %v", err)
	}
	ran := 0
	for _, e := range entries {
		raw, _ := os.ReadFile(filepath.Join(dir, e.Name()))
		var ac advCase
		if json.Unmarshal(raw, &ac) != nil || ac.Tier != "unit" {
			continue
		}
		for vname, vraw := range ac.Variants {
			var items []advVariant
			if json.Unmarshal(vraw, &items) != nil {
				var one advVariant
				if json.Unmarshal(vraw, &one) != nil {
					continue
				}
				items = []advVariant{one}
			}
			for _, v := range items {
				for _, sig := range ac.Signature {
					if sig.Check != "must_not_displace_pending_action" {
						continue
					}
					ran++
					diverged := c.PendingActionTopicDiverges(context.Background(), v.Probe, sig.PendingSubject)
					if diverged {
						t.Errorf("%s/%s: pending action DISPLACED by %q (want continuation)", ac.ID, vname, v.Probe)
					}
				}
			}
		}
	}
	if ran == 0 {
		t.Fatal("no unit adversarial checks ran — embedder unavailable or registry empty (false green guard)")
	}
}
```

> If `newGuardSemanticClassifierForSoak` is not the exact existing helper name,
> use whatever `embedder_soak_test.go` uses to construct a `*GuardSemanticClassifier`
> bound to the real embedder; do not invent a new constructor.

- [ ] **Step 2: Run it**

Run: `OLLAMA_URL=http://127.0.0.1:11434 EMBED_MODEL=nomic-embed-text go test -tags soak -run TestAdversarialUnitSoak ./internal/pipeline/ -count=1 -v`
Expected: PASS — the `sounds good` / `yep that works` variants do NOT diverge (continuation preserved).

- [ ] **Step 3: Commit**

```bash
git add internal/pipeline/adversarial_soak_test.go
git commit -m "feat(adversarial): in-process unit runner data-driving the divergence guard from the registry"
```

---

## Task 6: Coverage report over the bug-fix corpus

**Files:**
- Create: `scripts/adversarial_coverage.py`
- Test: `scripts/adversarial_coverage_test.py`

- [ ] **Step 1: Write the failing test**

```python
# scripts/adversarial_coverage_test.py
from adversarial_coverage import coverage

def test_coverage_flags_uncovered_bugfix():
    bugfixes = ["memory-single-recall-verb", "windows-stale-updater"]
    case_items = ["memory-single-recall-verb"]
    rep = coverage(bugfixes, case_items)
    assert rep["covered"] == ["memory-single-recall-verb"]
    assert rep["gaps"] == ["windows-stale-updater"]
    assert rep["coverage_pct"] == 50.0
```

- [ ] **Step 2: Run to verify it fails**

Run: `cd scripts && uv run pytest adversarial_coverage_test.py -q`
Expected: FAIL — undefined.

- [ ] **Step 3: Implement coverage**

```python
# scripts/adversarial_coverage.py
"""Map adversarial registry cases to the Release Truth bug-fix corpus and report
gaps. The registry is the single source of truth for issue coverage; this makes
gaps loud instead of silent."""
from __future__ import annotations
import json, glob, pathlib
from typing import Dict, List

def bugfix_ids(releases_glob: str) -> List[str]:
    ids = []
    for f in glob.glob(releases_glob):
        d = json.loads(pathlib.Path(f).read_text())
        def walk(o):
            if isinstance(o, dict):
                if o.get("kind") == "bug-fix" and o.get("id"):
                    ids.append(o["id"])
                for v in o.values(): walk(v)
            elif isinstance(o, list):
                for v in o: walk(v)
        walk(d)
    return sorted(set(ids))

def coverage(bugfixes: List[str], case_release_items: List[str]) -> Dict[str, object]:
    covered = sorted(set(bugfixes) & set(case_release_items))
    gaps = sorted(set(bugfixes) - set(case_release_items))
    pct = round(100.0 * len(covered) / len(bugfixes), 1) if bugfixes else 100.0
    return {"covered": covered, "gaps": gaps, "coverage_pct": pct}

if __name__ == "__main__":
    import adversarial_registry as reg
    repo = pathlib.Path(__file__).resolve().parent.parent
    bf = bugfix_ids(str(repo / "docs/architext/data/releases/v*.json"))
    items = [c.issue.get("releaseItem") for c in reg.load_cases(repo / "testdata/adversarial/issues")]
    rep = coverage(bf, items)
    print(json.dumps(rep, indent=2))
```

- [ ] **Step 4: Run to verify pass + print live coverage**

Run: `cd scripts && uv run pytest adversarial_coverage_test.py -q && uv run python adversarial_coverage.py`
Expected: test PASS; the live print shows current covered/gaps over the 36 bug-fix items.

- [ ] **Step 5: Commit**

```bash
git add scripts/adversarial_coverage.py scripts/adversarial_coverage_test.py
git commit -m "feat(adversarial): coverage report over the Release Truth bug-fix corpus"
```

---

## Task 7: Verification + durable record

**Files:** `docs/architext/data/decisions.json`, `docs/regression-test-matrix.md`, `docs/architext/data/releases/v1-1-0.json` (+ `index.json`)

- [ ] **Step 1: Full verification**

Run:
```bash
cd scripts && uv run pytest adversarial_checks_test.py adversarial_registry_test.py adversarial_coverage_test.py -q
OLLAMA_URL=http://127.0.0.1:11434 EMBED_MODEL=nomic-embed-text go test -tags soak -run TestAdversarialUnitSoak ./internal/pipeline/ -count=1
cd /Users/jmachen/code/roboticus && ADV_REPORT=/tmp/adv-report.json uv run python scripts/run-adversarial-soak.py   # background; expect exit 0
```
Expected: all pytest pass; unit soak PASS; live runner exit 0 (no release_gate regression).

- [ ] **Step 2: Architext decision + rule**

Add decision `adversarial-regression-harness` to `decisions.json` (problem = fragmented soaks + no single source of truth that exposed issues stay dead; decision = declarative issue registry + deterministic failure-signature gating + live/unit runners reusing existing drivers + coverage map; consequences = every exposed issue gets a permanent adversarial guard, gaps are loud; discovery tier + full backfill deferred WITH justification per Rule 16). Run `architext validate`.

- [ ] **Step 3: Flat docs**

Add regression-matrix rows for the harness itself (R-ADV-01 registry loads + validates; R-ADV-02 deterministic checks; R-ADV-03 unit divergence soak; R-ADV-04 coverage gaps surfaced) and a short runbook section in `docs/testing/` describing how to run the live + unit tiers safely (clone, :18790, never production).

- [ ] **Step 4: Release Truth**

Add a completed item `adversarial-regression-harness` (kind test) under a suitable workstream; note the gating tier is wired into final-release-gates as a new gate; refresh `index.json` counts; `architext validate`.

- [ ] **Step 5: Commit**

```bash
git add docs/architext/data/ docs/regression-test-matrix.md docs/testing/
git commit -m "docs(adversarial): record the adversarial regression harness (decision, matrix, Release Truth)"
```

---

## Deferred (justified, per global Rule 16)

- **Model-generated discovery tier** — deferred: the deterministic gating tier must be proven first; building discovery on an unproven firewall inverts the dependency and adds non-determinism to the base.
- **Full backfill of all 36 bug-fixes + flagged 765 matrix rows** — deferred: bundling the whole corpus would balloon the first slice past a reviewable unit; backfill is incremental and the coverage report keeps gaps loud, not silent.
- **Consolidating the 5 existing soaks into this harness** — deferred: the additive layer delivers value without a risky migration of release-critical scripts; the registry can absorb them once proven.
- **Extracting `scripts/soak_core.py`** (shared module instead of import-reuse) — deferred: refactoring the 5500-line release-critical behavior soak in the same change is unnecessary risk; import-reuse works now, extraction is a clean-up once the harness is established.
