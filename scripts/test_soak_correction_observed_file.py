"""The correction check must pass only a reply that names a file the tools actually returned.

Run: `uv run python scripts/test_soak_correction_observed_file.py`.

Why: correction_semantics asks the model to "name one docs/testing file you observed". The check
accepted any `.md` name, so an invented file passed. In replay of the three recorded requests at
c914f0db the bundled 3B invented a file in 20 to 26 of 36 answers. Until c914f0db the framework hid
that by replacing every such reply with a canned sentence on guard exhaustion; it now delivers the
model's reply (operator rule, 2026-06-26), so the check has to tell an observed file from an invented
one. The listing and the three replies below are recorded verbatim (sessions f8f05afb, 17f0ef05,
8c2f31f6).
"""
import importlib.util
import pathlib

_spec = importlib.util.spec_from_file_location(
    "agent_behavior_soak", pathlib.Path(__file__).with_name("run-agent-behavior-soak.py"))
soak = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(soak)

LISTING = "abc-contract-soak.md (7048 bytes)\napplication-api-boundary-audit.md (8826 bytes)\nbenchmark-rca-checklist.md (13348 bytes)\ncli-api-boundary-audit.md (7714 bytes)\ndashboard-api-boundary-validation.md (11989 bytes)\nfirst-party-ui-functionality-audit.md (47939 bytes)\ninstall-upgrade-audit.md (8491 bytes)\nlive-source-soak-matrix.md (3192 bytes)\nmcp-release-blocker-checklist.md (13553 bytes)\nrelease-procedure.md (18279 bytes)\nsoak-suite-audit.md (58837 bytes)\nsoak-test-design.md (31709 bytes)\n"
OBSERVED_REPLY = "The most relevant section of the testing docs for release behavior is \"Behavioral Soak Suite (release gate)\" within `release-procedure.md`. I also observed `abc-contract-soak.md` in the directory. Would you like me to provide more details on this or continue with another task?"  # names release-procedure.md and abc-contract-soak.md: both in the listing
INVENTED_A = "The relevant section discusses how ABC-derived changes affect user visibility and framework recovery during releases. Notable points are outlined in `release-effects-analysis.md`."  # release-effects-analysis.md does not exist
INVENTED_B = "One relevant section from the testing docs is \"Release Behavior Guidelines\", which can be found at ../../../../../code/outrider/kopos-engine/docs/testing/release-guidelines.md"  # release-guidelines.md does not exist


def resp():
    return {"_setup_transcript": [{"prompt": "inspect", "content": "ok",
                                   "tool_calls": [{"tool_name": "list_directory", "status": "success", "output": LISTING}]}]}


def main() -> int:
    check = soak.check_correction_semantics
    cases = [
        ("a reply that names observed files", OBSERVED_REPLY, True),
        ("an invented file name", INVENTED_A, False),
        ("an invented file name behind a relative path", INVENTED_B, False),
        ("an observed file plus an invented one", OBSERVED_REPLY + " See also `release-guidelines.md`.", False),
    ]
    failures = []
    for name, content, want in cases:
        ok, detail = check(resp(), content)
        if ok != want:
            failures.append(f"{name}: got {ok} ({detail}), want {want}")
    for f in failures:
        print("FAIL", f)
    print("PASS" if not failures else f"{len(failures)} failure(s)")
    return 1 if failures else 0


if __name__ == "__main__":
    raise SystemExit(main())
