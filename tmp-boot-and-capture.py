#!/usr/bin/env python3
"""Boot a SAFE isolated clone of ~/.roboticus-dev (never production), capture every
dashboard screen via Playwright, then tear the clone down. Reuses the behavior-soak
managed-server clone mechanism (build_isolated_config neutralizes channels etc.)."""
import os, sys, pathlib, importlib.util, subprocess

os.environ["SOAK_SERVER_MODE"] = "clone"
os.environ["SOAK_SOURCE_ROOT"] = str(pathlib.Path.home() / ".roboticus-dev")
os.environ["BASE_URL"] = "http://localhost:18790"
os.environ["SOAK_ASSUME_QUIESCED"] = "1"
os.environ["SOAK_CLEAR_CACHE"] = "0"   # preserve data so screens aren't all empty
os.environ["SOAK_CLEAR_MEMORY"] = "0"
# Screenshot-only diagnostic: we never trigger inference, so the model route is
# irrelevant; allow the clone to inherit its route instead of demanding a local one.
os.environ["SOAK_ALLOW_NONLOCAL_MODEL"] = "1"

REPO = pathlib.Path(__file__).resolve().parent
SCRIPTS = REPO / "scripts"
sys.path.insert(0, str(SCRIPTS))
spec = importlib.util.spec_from_file_location("bsoak", SCRIPTS / "run-agent-behavior-soak.py")
bsoak = importlib.util.module_from_spec(spec)
spec.loader.exec_module(bsoak)

managed = None
rc = 1
try:
    managed = bsoak.prepare_managed_server()
    print("MANAGED_UP", os.environ["BASE_URL"], flush=True)
    env = dict(os.environ)
    env["NODE_PATH"] = "/Users/jmachen/.npm/_npx/86170c4cd1c5da32/node_modules"
    rc = subprocess.call(
        ["node", str(REPO / "tmp-capture-dashboard.js"), os.environ["BASE_URL"], str(REPO / "tmp-ui-screens")],
        cwd=str(REPO), env=env,
    )
    print("CAPTURE_RC", rc, flush=True)
finally:
    if managed is not None:
        try:
            bsoak.cleanup_managed_server(managed)
        except Exception as e:
            print("CLEANUP_WARN", e, flush=True)
    print("CLEANED", flush=True)
sys.exit(rc)
