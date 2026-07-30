# Test the chat-host bind guard. Run: uv run python scripts/test_soak_chat_host_guard.py
#
# Why this exists (measured 2026-07-30). A standalone seed-baseline run produced two scenario
# failures in 0.08s and 0.18s having measured nothing: the daemon reported healthy at 17:39:58 and
# the first scenario fired at 17:39:58, the same second, while a 4.9GB model was still loading. Every
# provider attempt failed with 'network error ... :19791/v1/chat/completions' and the run scored 28
# provider fallbacks as behavioural results.
#
# preflight_primary_route RAN AND PASSED: it validates the route statically (config coherent, GGUF on
# disk) and cannot see whether the host is listening when the first turn fires. assert_bundled_
# sidecar_bound guards the EMBEDDER only -- the log even says 'sidecar bind guard skipped'. So the
# suite is correct only as a side effect of stage ordering (local-chat-host runs first and warms the
# model), which is worse than failing because the masking is invisible.
#
# PORT-OPEN IS NOT ENOUGH and that is the subtle half: a bundled chat host whose GGUF is not properly
# pinned serves a small floor model while status reports success. A guard that accepted a listening
# socket would score the floor model under the pinned model's name -- the same phantom, one level
# down. So these tests pin the model-identity check, not just liveness.
import http.server
import importlib.util
import json
import pathlib
import sys
import tempfile
import threading

_spec = importlib.util.spec_from_file_location(
    "soak", pathlib.Path(__file__).parent / "run-agent-behavior-soak.py")
mod = importlib.util.module_from_spec(_spec)
sys.modules["soak"] = mod
try:
    _spec.loader.exec_module(mod)
except SystemExit:
    pass


def check(name, cond):
    print(("PASS" if cond else "FAIL"), name)
    assert cond, name


def write_config(primary: str, gguf: str) -> pathlib.Path:
    p = pathlib.Path(tempfile.mkdtemp()) / "roboticus.toml"
    p.write_text(
        f"[models]\nprimary = '{primary}'\nfallbacks = []\n\n"
        f"[models.local_chat_host.gguf]\nfile = '{gguf}'\n",
        encoding="utf-8")
    return p


class _Models(http.server.BaseHTTPRequestHandler):
    served = ""

    def do_GET(self):  # noqa: N802
        body = json.dumps({"data": [{"id": self.served}]}).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *a):  # silence
        pass


def serve(model_id: str):
    _Models.served = model_id
    srv = http.server.HTTPServer(("127.0.0.1", 0), _Models)
    threading.Thread(target=srv.serve_forever, daemon=True).start()
    return srv, srv.server_address[1]


PINNED = "Ministral-8B-Instruct-2410-Q4_K_M.gguf"

# --- the skip path: a cloud primary needs no local host, so the guard must not fire ---
cloud = write_config("deepseek/deepseek-v4-flash", PINNED)
check("a cloud primary yields no pinned gguf", mod.config_primary_bundled_gguf(cloud) is None)
mod.assert_chat_host_serving(cloud, 1, 1)  # must return, not raise, despite a dead port
check("a cloud primary skips the guard entirely", True)

# --- detection: a bundled primary must resolve its pinned GGUF ---
bundled = write_config(f"bundled-llama.cpp/{PINNED}", PINNED)
check("a bundled primary yields the pinned gguf",
      mod.config_primary_bundled_gguf(bundled) == PINNED)

# --- THE MEASURED FAILURE: nothing listening must ABORT, not proceed ---
raised = None
try:
    mod.assert_chat_host_serving(bundled, 1, 2)  # port 1: nothing there
except RuntimeError as exc:
    raised = str(exc)
check("nothing listening aborts", raised is not None)
check("the abort names the port", raised is not None and ":1" in raised)
check("the abort names the pinned model", raised is not None and PINNED in raised)
check("the abort explains the consequence (fallback scored as primary)",
      raised is not None and "fallback" in raised.lower())
check("the abort names its override knob",
      raised is not None and "SOAK_CHAT_HOST_BIND_TIMEOUT" in raised)

# --- THE SUBTLE FAILURE: listening, but serving a DIFFERENT model ---
srv, port = serve("Qwen2.5-1.5B-Instruct-Q4_K_M.gguf")  # the floor model
raised = None
try:
    mod.assert_chat_host_serving(bundled, port, 5)
except RuntimeError as exc:
    raised = str(exc)
srv.shutdown()
check("a listening host serving the WRONG model aborts", raised is not None)
check("the mismatch abort names what is actually served",
      raised is not None and "1.5B" in raised)
check("the mismatch abort names what was expected",
      raised is not None and PINNED in raised)

# --- the happy path: serving the pinned model proceeds ---
srv, port = serve(f"/models/{PINNED}")
ok = True
try:
    mod.assert_chat_host_serving(bundled, port, 5)
except RuntimeError as exc:
    ok = False
    print("   unexpected:", exc)
srv.shutdown()
check("serving the pinned model proceeds", ok)

# --- wiring: a guard nothing calls is inert, and that is the shape of every defect found today ---
src = (pathlib.Path(__file__).parent / "run-agent-behavior-soak.py").read_text(encoding="utf-8")
check("prepare_managed_server calls the guard", "assert_chat_host_serving(managed.config_path" in src)
check("the guard runs AFTER health and the embedder guard",
      src.index("assert_bundled_sidecar_bound(managed.config_path")
      < src.index("assert_chat_host_serving(managed.config_path"))
check("the chat port is derived, not hardcoded", "+ 1001" in src)

print("\nall chat-host guard checks passed")
