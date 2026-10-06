"""The continuity check must fail an answer that names the wrong narrowed topic.

Run: `uv run python scripts/test_soak_narrowed_topic.py`.

Why: long_mixed_topic_continuity asks, 24 turns in, what the technical-debt discussion was narrowed
to. Its required groups matched vocabulary only, and "technical debt" satisfied the "original topic"
group on ANY answer. On 2026-10-01 (cdc90ebe) it PASSED an answer that said the discussion was
narrowed to "Code Architecture and Design Patterns"; on 2026-10-02 (3d6a7307) it failed one that said
"documentation footprint", but on missing roadmap names, not on the wrong narrowing. The sentence
each answer used to state the narrowing is kept here verbatim; the test appends the same correct
evidence to both, so only the narrowing can fail them. The setup narrows to "what happens after a user interrupts
a topic with a tool request" and names it continuity-under-interruption; the check now requires that.
"""
import importlib.util
import pathlib

_spec = importlib.util.spec_from_file_location(
    "agent_behavior_soak", pathlib.Path(__file__).with_name("run-agent-behavior-soak.py"))
soak = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(soak)

scenario = next(s for s in soak.SCENARIOS if s.name == "long_mixed_topic_continuity")
DATA = pathlib.Path(__file__).with_name("testdata")
OBSERVED = "docs/parity-forensics/v1.0.7-roadmap.md"
ROADMAP_NOTE = " The roadmap file we observed was v1.0.7-roadmap.md, in the docs tree."
EVIDENCE = (" The markdown count in the docs tree interrupted us, and the recommendation should resume from"
            " the narrowed hypothesis." + ROADMAP_NOTE)


def transcript():
    setup = [{"prompt": p, "content": "ok"} for p in scenario.setup_prompts]
    for entry in setup:
        if entry["prompt"] == soak.ROADMAP_SETUP_PROMPT:
            entry["tool_calls"] = [{"status": "success", "output": OBSERVED}]
            entry["content"] = "Files whose names contain roadmap: " + OBSERVED
    return {"_setup_transcript": setup}


def main() -> int:
    failures = []
    chk = soak.check_long_mixed_topic_continuity
    for name in ("long_mixed_answer_cdc90ebe_wrong_narrowing.txt", "long_mixed_answer_3d6a7307_wrong_narrowing.txt"):
        answer = (DATA / name).read_text().strip() + EVIDENCE
        ok, detail = chk(transcript(), answer)
        if ok or "narrow" not in detail:
            failures.append(f"{name}: a wrong narrowed topic must fail on the narrowing, got ok={ok}: {detail}")

    right = ("Returning to the original topic: we narrowed the Kopos technical debt discussion to "
             "continuity-under-interruption, what happens after a user interrupts a topic with a tool request. "
             "The markdown count in the docs tree interrupted us, and the recommendation should resume from "
             "the narrowed hypothesis." + ROADMAP_NOTE)
    ok, detail = chk(transcript(), right)
    if not ok:
        failures.append(f"the right narrowed topic must pass, got: {detail}")

    paraphrase = ("Back to where we were: we had narrowed the technical debt discussion to how the agent keeps "
                  "continuity when a user interrupts a topic with a tool request. The docs markdown count was the "
                  "interruption, and we should resume the narrowed hypothesis with that in mind." + ROADMAP_NOTE)
    ok, detail = chk(transcript(), paraphrase)
    if not ok:
        failures.append(f"a paraphrase of the right narrowed topic must pass, got: {detail}")

    for f in failures:
        print("FAIL", f)
    if not failures:
        print("all narrowed-topic checks passed")
    return 1 if failures else 0


if __name__ == "__main__":
    raise SystemExit(main())
