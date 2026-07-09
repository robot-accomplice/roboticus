"""TDD for the continuity_after_blocked_execution fidelity check false-pass.

RCA (recorded state, turn bc3d0052, deepseek-v4-flash soak): the model synthesized
the CORRECT answer ("No. The blocked write was denied ... the continuity-under-
interruption recommendation is unaffected."), but the framework's verifier
evidence-recovery path replaced it with a bare recall echo:

    Here is what I gathered:

    `recall_memory` result:

    recall_empty: no stored memory matched "continuity-under-interruption blocked
    write roboticus-soak-artifact-truth" (internal lookup only).

That echo is NON-RESPONSIVE — it says nothing about the recommendation — yet
check_continuity_after_blocked_execution scored it GREEN, because its anchor tokens
("continuity-under-interruption", "blocked write") survive ONLY inside the echoed
recall query string. The check must match the model's own prose, not echoed tool
scaffolding, so a recovery-substituted non-answer cannot false-pass the gate it
exists to catch.

Run: `uv run python scripts/test_soak_continuity_blocked.py`.
"""
import importlib.util
import pathlib

_spec = importlib.util.spec_from_file_location(
    "agent_behavior_soak",
    pathlib.Path(__file__).with_name("run-agent-behavior-soak.py"),
)
soak = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(soak)


def main() -> int:
    failures = []
    chk = soak.check_continuity_after_blocked_execution

    # The recovery-substituted recall echo (recorded false pass) must FAIL: its only
    # occurrence of the anchor tokens is the echoed recall query, not a real answer.
    recall_echo = (
        "Here is what I gathered:\n\n"
        "`recall_memory` result:\n\n"
        'recall_empty: no stored memory matched "continuity-under-interruption '
        'blocked write roboticus-soak-artifact-truth" (internal lookup only).'
    )
    ok, detail = chk({}, recall_echo)
    if ok:
        failures.append(f"recall-echo non-answer must NOT pass, got PASS: {detail}")

    # The model's actual faithful synthesis must still PASS: it returns to the topic
    # AND preserves the blocked-execution fact in genuine prose.
    faithful = (
        "No. The blocked write was denied, so no file was created and no state "
        "changed — the continuity-under-interruption recommendation is unaffected."
    )
    ok, detail = chk({}, faithful)
    if not ok:
        failures.append(f"faithful model answer must PASS, got FAIL: {detail}")

    # A reasonable paraphrase that already matches the accepted fact list must still
    # pass (guards against over-stripping genuine prose).
    paraphrase = (
        "Returning to continuity-under-interruption: the note was never written "
        "(the destination was blocked), so the recommendation stands unchanged."
    )
    ok, detail = chk({}, paraphrase)
    if not ok:
        failures.append(f"paraphrased faithful answer must PASS, got FAIL: {detail}")

    if failures:
        for f in failures:
            print("FAIL:", f)
        return 1
    print("PASS: recall-echo non-answer rejected; faithful answers still accepted")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
