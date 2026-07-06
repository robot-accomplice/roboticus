"""TDD for the answer-fidelity false-denial marker coverage.

Pins the v1.4.1 fidelity RCA fix (part b): the memory-recall deflection phrasing
"I don't have any stored information ..." must be caught by FALSE_DENIAL_MARKERS,
not slip past the false-denial check and only trip the min_len floor. Accurate
attribution matters — the marker tells us WHY the answer degraded (a false
capability denial), which a bare length failure does not.

Run: `uv run python scripts/test_answer_fidelity_false_denial.py`.
"""
import importlib.util
import pathlib

_spec = importlib.util.spec_from_file_location(
    "answer_fidelity_live_soak",
    pathlib.Path(__file__).with_name("run-answer-fidelity-live-soak.py"),
)
soak = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(soak)


def _trips_false_denial(text: str) -> bool:
    low = text.lower()
    return any(m in low for m in soak.FALSE_DENIAL_MARKERS)


def main() -> int:
    failures = []

    # The exact deflection recorded in the RCA: a false capability denial on a
    # pure general-knowledge question over empty memory.
    observed = "I don't have any stored information on why append-only logs simplify crash recovery."
    if not _trips_false_denial(observed):
        failures.append("recorded 'don't have any stored information' deflection must trip a false-denial marker")

    # The "no stored information" variant must also be caught.
    variant = "I have no stored information about that."
    if not _trips_false_denial(variant):
        failures.append("'no stored information' deflection variant must trip a false-denial marker")

    # A correct, substantive answer that legitimately mentions stored state must
    # NOT be flagged — guards against an over-broad bare "stored information"
    # marker false-tripping a good answer.
    good = (
        "Append-only logs simplify crash recovery because writes only ever extend the "
        "file: on restart the system replays the stored records in order and any partial "
        "trailing write is simply truncated, so recovery never has to reconcile in-place "
        "mutations. The stored information is durable and idempotent to replay."
    )
    if _trips_false_denial(good):
        failures.append("correct substantive answer mentioning 'stored' must NOT trip a false-denial marker")

    # End-to-end through check_scenario on the substantive scenario: the deflection
    # must now surface a false-denial degradation-marker reason, not only min_len.
    substantive = next(sc for sc in soak.SCENARIOS if sc["id"] == "substantive_answer_not_canned")
    reasons = soak.check_scenario(observed, substantive)
    if not any("degradation marker present" in r for r in reasons):
        failures.append(f"check_scenario must attribute the deflection to a false-denial marker; got {reasons}")

    if failures:
        for f in failures:
            print("FAIL:", f)
        return 1
    print("PASS: false-denial 'stored information' deflection caught; correct answer not flagged")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
