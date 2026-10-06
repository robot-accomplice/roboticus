# Test that the soak survives, detects, and reports the loss of its own instance home.
# Run: uv run python scripts/test_soak_instance_home_loss.py
#
# Why this exists: on 2026-09-30 baseline-primary failed and kept nothing usable. Something deleted
# every child of the isolated .kopos directory mid-run (config, keystore, state.db, logs, workspace)
# while leaving the directory itself. The server recreated machine-id at 14:44 and an empty
# state.db, then answered every request with HTTP 500 for twenty minutes. The 2026-08-27 root
# kopos-agent-fresh-ku4ctj8a carries the same signature. Nothing identified the deleter, because
# the server log lived INSIDE the directory that was wiped, so the evidence went with the damage.
#
# Four properties are pinned here, each one a way the 09-30 run went blind:
#
#   1. The server log lives OUTSIDE the instance home, so a wipe of the home cannot take it.
#   2. A canary notices the loss within one poll, records the process tree next to the log, and
#      stops the server, instead of letting the stage burn its remaining scenarios on 500s.
#   3. A blind log monitor (log_health available=False) fails the stage. The harness reporting
#      that its own instrument saw nothing is not a pass.
#   4. Retention says so when the server log is missing, rather than skipping it in silence.
import contextlib
import importlib.util
import io
import pathlib
import shutil
import subprocess
import sys
import tempfile
import time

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


def wipe_children(directory: pathlib.Path) -> None:
    """Reproduce the observed damage: every child goes, the directory itself stays."""
    for child in directory.iterdir():
        if child.is_dir():
            shutil.rmtree(child)
        else:
            child.unlink()


def managed_with_fake_server(tmp: pathlib.Path):
    iso = tmp / "root_parent" / ".kopos"
    (iso / "workspace").mkdir(parents=True)
    (iso / "kopos.toml").write_text("[agent]\nname = 'soak'\n")
    (iso / "state.db").write_bytes(b"")
    server_log = mod.managed_server_log_path(iso)
    server_log.write_text("14:42:01 server: turn started\n")
    # A real process in its own session, so the canary's stop path (killpg) is exercised for real.
    proc = subprocess.Popen(["sleep", "60"], start_new_session=True)
    return mod.ManagedServer(
        mode="clone",
        source_root=tmp / "src",
        isolated_root=iso,
        config_path=iso / "kopos.toml",
        db_path=iso / "state.db",
        workspace_path=iso / "workspace",
        log_path=iso / "logs",
        pid_path=iso / "kopos.pid",
        wallet_path=iso / "wallet.enc",
        backup_dir=tmp / "backup",
        before_hashes={},
        process=proc,
        server_log=server_log,
    )


def wait_for(cond, timeout_s: float) -> bool:
    deadline = time.time() + timeout_s
    while time.time() < deadline:
        if cond():
            return True
        time.sleep(0.05)
    return cond()


with tempfile.TemporaryDirectory() as _td:
    tmp = pathlib.Path(_td)

    # 1. THE LOG IS OUTSIDE THE BLAST RADIUS.
    iso = tmp / "p1" / ".kopos"
    log_path = mod.managed_server_log_path(iso)
    check("the server log is not inside the instance home",
          iso not in log_path.parents)
    check("it sits in the run directory, so full-root retention still keeps it",
          log_path.parent == iso.parent)
    iso.mkdir(parents=True)
    (iso / "kopos.toml").write_text("x")
    log_path.write_text("evidence\n")
    wipe_children(iso)
    check("the log survives the wipe observed on 2026-09-30",
          log_path.exists() and log_path.read_text() == "evidence\n")

    # 2a. THE CANARY STAYS QUIET WHILE THE HOME IS INTACT. Without this, a canary that always
    #     fires would pass every check below.
    mod.INSTANCE_HOME_LOST.clear()
    quiet = managed_with_fake_server(tmp / "p2a")
    mod.start_instance_home_canary(quiet, interval_s=0.05)
    time.sleep(0.5)
    check("an intact home does not trip the canary", not mod.INSTANCE_HOME_LOST.is_set())
    check("and the server is left running", quiet.process.poll() is None)
    quiet.process.kill()
    quiet.process.wait()

    # 2b. THE CANARY FIRES ON THE WIPE.
    mod.INSTANCE_HOME_LOST.clear()
    managed = managed_with_fake_server(tmp / "p2b")
    mod.start_instance_home_canary(managed, interval_s=0.05)
    wipe_children(managed.isolated_root)
    fired = wait_for(mod.INSTANCE_HOME_LOST.is_set, 5.0)
    check("the canary fires within a few polls of the wipe", fired)
    detail = mod.instance_home_lost_detail() or ""
    check("the detail names the missing config", str(managed.config_path) in detail)
    evidence = managed.isolated_root.parent / mod.INSTANCE_HOME_EVIDENCE_NAME
    check("the evidence file is written outside the instance home", evidence.exists())
    if evidence.exists():
        text = evidence.read_text()
        check("the evidence records the server's process tree (the sleep stands in for it)",
              str(managed.process.pid) in text and "sleep" in text)
    check("the server is stopped, so the in-flight turn ends now rather than at its timeout",
          wait_for(lambda: managed.process.poll() is not None, 30.0))
    if managed.process.poll() is None:
        managed.process.kill()
        managed.process.wait()
    mod.INSTANCE_HOME_LOST.clear()

    # 3. A BLIND LOG MONITOR FAILS THE STAGE, but only where a log was expected.
    missing = {"available": False, "reason": "log file missing", "path": "/x/behavior-soak-server.log"}
    check("a managed run whose log monitor saw nothing fails",
          bool(mod.log_health_failure(missing, "clone")))
    check("the failure says why", "log file missing" in (mod.log_health_failure(missing, "fresh") or ""))
    check("a managed run with a readable log does not fail on this rule",
          mod.log_health_failure({"available": True}, "clone") is None)
    external = {"available": False, "reason": "external server mode has no managed daemon log"}
    check("external mode never had a log, so it is not failed for lacking one",
          mod.log_health_failure(external, "external") is None)

    # 4. RETENTION IS LOUD ABOUT A MISSING LOG.
    gone = managed_with_fake_server(tmp / "p4")
    gone.process.kill()
    gone.process.wait()
    gone.server_log.unlink()
    mod.stop_managed_server = lambda m: None
    mod.verify_or_restore = lambda m: []
    mod.KEEP_ISOLATED_ROOT = True
    mod.SOAK_FAILURE_DIR = tmp / "p4" / "failures"
    mod.DB_SNAPSHOT_PATH = ""
    err = io.StringIO()
    with contextlib.redirect_stderr(err):
        mod.cleanup_managed_server(gone, retain_reason="1 scenario failure(s)")
    check("a missing server log at retention produces a WARN naming the path",
          "WARN" in err.getvalue() and str(gone.server_log) in err.getvalue())


# 5. ONE ODD PROCESS NAME MUST NOT BLIND THE EVIDENCE. On 2026-10-01 a process on the maintainer's
#    host had a non-UTF-8 byte (0xae) in its command line. ps output was decoded strictly, so the whole
#    decode failed and instance-home-lost.txt would have said "(ps failed: ...)" instead of the tree.
class _FakeCompleted:
    def __init__(self, stdout):
        self.stdout = stdout


def _fake_ps(*_a, **kw):
    raw = (b"  PID  PPID  PGID STARTED                      COMMAND\n"
           b" 4242     1  4242 Wed Oct  1 14:00:00 2026     kopos serve --config x\n"
           b"  777     1   777 Wed Oct  1 13:00:00 2026     /Applications/Some\xaeApp --flag\n")
    # Behave like subprocess.run: text=True decodes strictly and raises on the bad byte.
    return _FakeCompleted(raw.decode("utf-8") if kw.get("text") else raw)


_orig_run = mod.subprocess.run
mod.subprocess.run = _fake_ps
try:
    tree = mod._server_process_tree(type("M", (), {"process": type("P", (), {"pid": 4242})()})())
finally:
    mod.subprocess.run = _orig_run
check("a non-UTF-8 byte elsewhere in ps output does not break the capture", "ps failed" not in tree)
check("and the server's own row is still recorded", "kopos serve" in tree and "SomeApp" not in tree)

if _failures:
    print(f"\n{len(_failures)} check(s) failed")
    sys.exit(1)
print("\nall soak instance-home-loss checks passed")
