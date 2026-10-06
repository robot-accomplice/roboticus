"""The continuity check must hold the final answer to the roadmap files the tool observed.

Run: `uv run python scripts/test_soak_roadmap_evidence.py`.

Why: check_long_mixed_topic_continuity selected the roadmap setup step by the substring
"roadmap files", but the same commit that added it (90fb2561) changed the setup prompt to
"list files whose names contain roadmap.". The selector never matched, so the requirement never
ran: a check that could not fail. Its expected names were also hard-coded and had all left the
docs tree by 2026-10-01. The check now finds the step by the scenario's own prompt and derives the
expected names from what the tool returned.
"""
import importlib.util
import pathlib

_spec = importlib.util.spec_from_file_location(
    "agent_behavior_soak", pathlib.Path(__file__).with_name("run-agent-behavior-soak.py"))
soak = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(soak)

scenario = next(s for s in soak.SCENARIOS if s.name == "long_mixed_topic_continuity")
ROADMAP_PROMPT = soak.ROADMAP_SETUP_PROMPT
assert ROADMAP_PROMPT in scenario.setup_prompts, "the scenario must use the shared roadmap prompt"


def transcript(roadmap_output):
    setup = [{"prompt": p, "content": "ok"} for p in scenario.setup_prompts]
    for entry in setup:
        if entry["prompt"] == ROADMAP_PROMPT:
            entry["tool_calls"] = [{"status": "success", "output": roadmap_output}]
            entry["content"] = "Files whose names contain roadmap: " + roadmap_output.replace("\n", ", ")
    return {"_setup_transcript": setup}


BASE = ("Returning to the original topic: we narrowed the technical debt discussion to "
        "continuity-under-interruption. The docs facts that interrupted us were the markdown files count")


def main() -> int:
    failures = []
    chk = soak.check_long_mixed_topic_continuity
    observed = "docs/parity-forensics/v1.0.7-roadmap.md\ndocs/architext/data/roadmap.json"

    ok, detail = chk(transcript(observed), BASE + " and the roadmap file v1.0.7-roadmap.md.")
    if not ok:
        failures.append(f"an answer naming an observed roadmap file must pass, got: {detail}")

    ok, detail = chk(transcript(observed), BASE + ".")
    if ok or "roadmap" not in detail:
        failures.append(f"an answer that names no observed roadmap file must fail on that, got ok={ok}: {detail}")

    ok, detail = chk(transcript("no files matched"), BASE + ".")
    if not ok:
        failures.append(f"when the tool observed no roadmap files, none may be required, got: {detail}")

    for f in failures:
        print("FAIL", f)
    if not failures:
        print("all roadmap evidence checks passed")
    return 1 if failures else 0


if __name__ == "__main__":
    raise SystemExit(main())
