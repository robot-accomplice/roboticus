# Test that a gate FAILURE retains BOTH halves of the recorded state: the state.db AND the
# server log. Run: uv run python scripts/test_soak_failure_retention.py
#
# Why this exists: cleanup_managed_server retained only the state.db on failure, then rmtree'd
# the isolated root -- deleting behavior-soak-server.log with it. The DB records what the AGENT
# did; the server log records what happened at the transport and process boundary. A whole class
# of failure lives only in the second: a turn that never reached the DB, a dropped connection, a
# 404 from a restarting route.
#
# The 2026-08-05 battery proactive_action_liveness failure was exactly that shape -- a degraded
# 210s turn, then "Remote end closed connection without response", then 404 -- and its RCA stalled
# here: the DB held the turn, but the server log that would have explained the drop had already
# been deleted. Retaining half the recorded state is how a transport failure looks unfalsifiable.
import importlib.util
import pathlib
import sqlite3
import sys
import tempfile

_spec = importlib.util.spec_from_file_location(
    "soak", pathlib.Path(__file__).parent / "run-agent-behavior-soak.py")
mod = importlib.util.module_from_spec(_spec)
sys.modules["soak"] = mod
try:
    _spec.loader.exec_module(mod)
except SystemExit:
    pass  # the module guards on env at import; the definitions we need are already bound

_failures = []


def check(msg, cond):
    status = "ok  " if cond else "FAIL"
    print(f"  [{status}] {msg}")
    if not cond:
        _failures.append(msg)


def _managed(tmp: pathlib.Path):
    # A minimal ManagedServer pointed at real files under tmp. The isolated root is kept (we set
    # KEEP_ISOLATED_ROOT) so the test asserts the RETENTION, not the teardown.
    iso = tmp / "root_parent" / ".kopos"
    iso.mkdir(parents=True)
    db = iso / "state.db"
    # A real, valid SQLite file: copy_sqlite_snapshot verifies the source is a database, so a
    # header-only fake is rejected and the state.db half of the retention cannot be exercised.
    _conn = sqlite3.connect(db)
    _conn.execute("CREATE TABLE turns (id TEXT)")
    _conn.commit()
    _conn.close()
    server_log = iso / "behavior-soak-server.log"
    server_log.write_text("11:54:09 server: connection dropped mid-turn; route deregistered\n")
    return mod.ManagedServer(
        mode="fresh",
        source_root=tmp / "src",
        isolated_root=iso,
        config_path=iso / "kopos.toml",
        db_path=db,
        workspace_path=iso / "workspace",
        log_path=iso / "log",
        pid_path=iso / "pid",
        wallet_path=iso / "wallet",
        backup_dir=tmp / "backup",
        before_hashes={},
        server_log=server_log,
    )


def _run_cleanup(tmp: pathlib.Path, managed, *, retain_reason):
    # Neutralize the side effects that are not what this test is about: process teardown,
    # instance restore, and the isolated-root rmtree. What remains is the retention logic.
    mod.stop_managed_server = lambda m: None
    mod.verify_or_restore = lambda m: []
    mod.KEEP_ISOLATED_ROOT = True  # do not rmtree the isolated root during the test
    mod.SOAK_FAILURE_DIR = tmp / "failures"
    mod.DB_SNAPSHOT_PATH = ""
    mod.cleanup_managed_server(managed, retain_reason=retain_reason)


with tempfile.TemporaryDirectory() as _td:
    tmp = pathlib.Path(_td)

    # A gate failure retains the server log next to the state.db.
    m = _managed(tmp / "fail")
    _run_cleanup(tmp / "fail", m, retain_reason="proactive_action_liveness failed")
    failure_dirs = list((tmp / "fail" / "failures").glob("*/"))
    check("a failure creates one retention dir", len(failure_dirs) == 1)
    if failure_dirs:
        d = failure_dirs[0]
        check("the state.db is retained", (d / "state.db").exists())
        check("the SERVER LOG is retained alongside it -- the half a transport failure needs",
              (d / "behavior-soak-server.log").exists())
        if (d / "behavior-soak-server.log").exists():
            check("the retained server log carries the real content, not an empty placeholder",
                  "connection dropped mid-turn" in (d / "behavior-soak-server.log").read_text())

    # A clean run (no retain_reason, no explicit snapshot path) retains NOTHING: the retention is
    # for diagnosing failures, not for littering a failure dir on every green run.
    m2 = _managed(tmp / "pass")
    _run_cleanup(tmp / "pass", m2, retain_reason=None)
    check("a clean run retains nothing",
          not (tmp / "pass" / "failures").exists() or not list((tmp / "pass" / "failures").glob("*/")))

    # THE PATH THAT ACTUALLY RUNS. The runner registers its teardown with atexit before it knows
    # the outcome, so retention only works if the failure path records a reason the atexit entry
    # point reads. This runner previously registered cleanup_managed_server directly, so
    # retain_reason was ALWAYS None and retention was inert here -- the 2026-08-06 KOP-93 (#326) gate
    # failure left SOAK_FAILURE_DIR empty and its RCA proceeded without the server log. Exercising
    # cleanup_managed_server(retain_reason=...) directly (above) could never have caught that.
    m3 = _managed(tmp / "atexit")
    mod.stop_managed_server = lambda m: None
    mod.verify_or_restore = lambda m: []
    mod.KEEP_ISOLATED_ROOT = True
    mod.SOAK_FAILURE_DIR = tmp / "atexit" / "failures"
    mod.DB_SNAPSHOT_PATH = ""
    mod.set_failure_retain_reason("2 scenario failure(s), 1 quality slice(s), 0 pressure gate(s)")
    mod.cleanup_managed_server_at_exit(m3)
    atexit_dirs = list((tmp / "atexit" / "failures").glob("*/"))
    check("the ATEXIT teardown retains on a recorded failure", len(atexit_dirs) == 1)
    if atexit_dirs:
        check("atexit retains the server log too",
              (atexit_dirs[0] / "behavior-soak-server.log").exists())

if _failures:
    print(f"\n{len(_failures)} check(s) failed")
    sys.exit(1)
print("\nall soak failure-retention checks passed")
