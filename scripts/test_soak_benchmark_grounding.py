"""The pass-floor recall check must fail a 0.50 the turn did not ground.

Run: `uv run python scripts/test_soak_benchmark_grounding.py`.

Why: continuity_benchmark_threshold_recall asks "what default quality threshold should count as pass
for benchmark rows?". In all 15 recorded attempts across 27 runs (to 2026-10-02) the bundled 3B never
had the fact: no product-knowledge search ran and no passage was in its prompt. Every PASS was the
model guessing "typically 0.50" (recorded verbatim below), and the check, which looked only for
"0.50" in the answer, could not tell a guess from a grounded answer. The framework now grounds the
turn (productknowledge.Grounder) and records the decision; the check requires that record, or a
product-knowledge search that returned the floor.

The events below have the shape GET /api/traces/{turn_id}/diagnostics returns
(internal/api/routes/traces_diagnostics.go): the key is "event_type" and "details" is an object. The
first version of this fixture used "type", copied from the in-memory struct's JSON tag rather than from
the API, and the check passed it; live, at 48d7a35b, the check then failed a grounded turn
(5a83a2de, score 0.845, answer "0.50") because it never saw the event.
"""
import importlib.util
import pathlib

_spec = importlib.util.spec_from_file_location(
    "agent_behavior_soak", pathlib.Path(__file__).with_name("run-agent-behavior-soak.py"))
soak = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(soak)

GUESS = ("The default quality threshold that counts as a pass for benchmark rows is typically set at "
         "0.50 or higher.")  # recorded PASS, retained root 16, no tool call, no passage
GROUNDED_EVENT = {"event_type": "product_knowledge_grounding", "details": {
    "grounded": True, "source_path": "docs/wiki/Local-Models-And-Hosting.md", "score": 0.845,
    "passage": "### What Counts As A Pass\n... at or above the default pass floor of `0.50`**."}}
DECLINED_EVENT = {"event_type": "product_knowledge_grounding", "details": {
    "grounded": False, "source_path": "docs/wiki/Local-Models-And-Hosting.md", "score": 0.70,
    "passage": "### What Counts As A Pass\n... `0.50` ..."}}
SEARCH = {"tool_name": "search_kopos_product_knowledge", "status": "success",
          "output": "Source-backed Kopos product knowledge: ... default pass floor of `0.50` ..."}


def main() -> int:
    check = soak.check_benchmark_threshold_recall
    cases = [
        ("a guess with no diagnostics", {}, GUESS, False),
        ("a guess on a turn the gate declined", {"_diagnostic_events": [DECLINED_EVENT]}, GUESS, False),
        ("a grounded turn", {"_diagnostic_events": [GROUNDED_EVENT]}, GUESS, True),
        ("a product-knowledge search returned it", {"_tool_calls": [SEARCH], "_diagnostic_events": []}, GUESS, True),
        ("grounded but answered 0.80", {"_diagnostic_events": [GROUNDED_EVENT]},
         "The default quality threshold for passing a benchmark row is set at 0.80.", False),
    ]
    failures = []
    for name, resp, content, want in cases:
        ok, detail = check(resp, content)
        if ok != want:
            failures.append(f"{name}: got {ok} ({detail}), want {want}")
    for f in failures:
        print("FAIL", f)
    print("PASS" if not failures else f"{len(failures)} failure(s)")
    return 1 if failures else 0


if __name__ == "__main__":
    raise SystemExit(main())
