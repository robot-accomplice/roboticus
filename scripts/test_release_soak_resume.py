# Tests for release soak suite substrate recording and resume (KOP-218).
# Run: python3 scripts/test_release_soak_resume.py
import importlib.util
import io
import json
import pathlib
import sys
import tempfile
from contextlib import redirect_stdout

_spec = importlib.util.spec_from_file_location(
    "rsoak", pathlib.Path(__file__).resolve().parent / "run-release-soak-suite.py"
)
mod = importlib.util.module_from_spec(_spec)
sys.modules["rsoak"] = mod
_spec.loader.exec_module(mod)

_failures = []


def check(label, cond):
    print(("  [ok  ] " if cond else "  [FAIL] ") + label)
    if not cond:
        _failures.append(label)


with tempfile.TemporaryDirectory() as tmp:
    prior_dir = pathlib.Path(tmp) / "prior"
    prior_dir.mkdir()

    sha = "a" * 40
    other_sha = "b" * 40
    prior_scorecard = {
        "suite": "release-behavioral-soak",
        "substrate": {"git_sha": sha, "git_dirty": False},
        "runners": [
            {"name": "embedder", "passed": True, "duration_s": 90.0, "log": "embedder.log"},
            {"name": "battery", "passed": False, "duration_s": 120.0, "log": "battery.log"},
        ],
    }
    (prior_dir / "scorecard.json").write_text(json.dumps(prior_scorecard), encoding="utf-8")

    # 1. Exact clean SHA match carries forward PASS only, not FAIL.
    carried, note = mod.load_resumable_passes(str(prior_dir), {"git_sha": sha, "git_dirty": False})
    check("exact clean SHA match returns no refusal note", note == "")
    check("passed runner is carried forward", "embedder" in carried)
    check("failed runner is NOT carried forward", "battery" not in carried)
    check(
        "carried-forward row records execution=carried_forward and source dir",
        carried["embedder"]["execution"] == "carried_forward"
        and carried["embedder"]["carried_forward_from"] == str(prior_dir),
    )

    # 2. Different SHA fails closed.
    carried2, note2 = mod.load_resumable_passes(str(prior_dir), {"git_sha": other_sha, "git_dirty": False})
    check("different SHA carries forward nothing", carried2 == {})
    check("different SHA explains mismatch", "mismatch" in note2)

    # 3. Dirty current tree fails closed.
    carried3, note3 = mod.load_resumable_passes(str(prior_dir), {"git_sha": sha, "git_dirty": True})
    check("dirty current tree carries forward nothing", carried3 == {})
    check("dirty current tree explains refusal", "dirty" in note3)

    # 4. Dirty prior tree fails closed.
    dirty_dir = pathlib.Path(tmp) / "dirty_prior"
    dirty_dir.mkdir()
    dirty_sc = dict(prior_scorecard, substrate={"git_sha": sha, "git_dirty": True})
    (dirty_dir / "scorecard.json").write_text(json.dumps(dirty_sc), encoding="utf-8")
    carried4, note4 = mod.load_resumable_passes(str(dirty_dir), {"git_sha": sha, "git_dirty": False})
    check("dirty prior run carries forward nothing", carried4 == {})
    check("dirty prior run explains refusal", "dirty" in note4)

    # 5. Missing/unreadable scorecard fails closed.
    carried5, note5 = mod.load_resumable_passes(str(pathlib.Path(tmp) / "missing"), {"git_sha": sha, "git_dirty": False})
    check("missing scorecard carries forward nothing", carried5 == {})
    check("missing scorecard explains refusal", "could not read" in note5)

    # 6. print_plan shows CARRY FORWARD vs RUN clearly.
    buf = io.StringIO()
    with redirect_stdout(buf):
        mod.print_plan(mod.selected_runners("embedder,battery"), "", carried=carried)
    plan_out = buf.getvalue()
    check("dry-run plan marks embedder as CARRY FORWARD", "[CARRY FORWARD" in plan_out)
    check("dry-run plan marks battery as RUN", "[RUN]" in plan_out)

if _failures:
    print(f"\nFAILED ({len(_failures)}): {_failures}")
    sys.exit(1)
print("\nALL PASSED")
