#!/usr/bin/env python3
"""Adversarial regression soak (live tier): runs tier:"live" registry cases and
their hand-authored variants against a CLONE of ~/.roboticus-dev on :18790,
applying deterministic failure-signature checks. Reuses the behavior-soak
managed-server + send_message. NEVER targets production (:18789).
"""
import os, sys, json, pathlib, importlib.util

SCRIPTS = pathlib.Path(__file__).resolve().parent
REPO = SCRIPTS.parent

# Safe rails + behavior-soak import-time globals (set BEFORE importing it).
os.environ.setdefault("BASE_URL", "http://localhost:18790")
os.environ.setdefault("SOAK_SERVER_MODE", "clone")
os.environ.setdefault("SOAK_SOURCE_ROOT", str(pathlib.Path.home() / ".roboticus-dev"))
os.environ.setdefault("SOAK_ASSUME_QUIESCED", "1")
# Pin a LOCAL model route so the isolated clone config cannot inherit cloud
# routes: the adversarial gate must be deterministic + cloud-free + reproducible.
# (The behavior-soak clone builder enforces this; default to the operator's
# preferred local model. Override with SOAK_LOCAL_MODEL=ollama/<model>.)
os.environ.setdefault("SOAK_LOCAL_MODEL", "ollama/qwen3:14b")
assert "18789" not in os.environ["BASE_URL"], "refusing to target production :18789"
assert os.environ["SOAK_SERVER_MODE"] == "clone", \
    f"adversarial runner requires clone mode; refusing SOAK_SERVER_MODE={os.environ['SOAK_SERVER_MODE']!r}"

sys.path.insert(0, str(SCRIPTS))
_spec = importlib.util.spec_from_file_location("bsoak", SCRIPTS / "run-agent-behavior-soak.py")
bsoak = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(bsoak)

import adversarial_registry as reg
import adversarial_checks as checks


def resolve_check(entry):
    spec = dict(entry)
    name = spec.pop("check")
    return checks.CHECK_FACTORIES[name](**spec)


def _assistant_text(resp):
    # Mirrors behavior soak: resp.get("content") is the assistant text key.
    return str(resp.get("content") or "") if isinstance(resp, dict) else str(resp)


def run():
    cases = [c for c in reg.load_cases(REPO / "testdata/adversarial/issues") if c.tier == "live"]
    managed = bsoak.prepare_managed_server()
    results = []
    try:
        for case in cases:
            sigs = [resolve_check(e) for e in case.failure_signature]
            for v in reg.expand_variants(case):
                try:
                    sid = None
                    for s in v.setup:
                        r = bsoak.send_message(s, session_id=sid)
                        # Threads session: chains r.get("session_id") or prior sid;
                        # non-dict responses leave sid unchanged.
                        sid = (r.get("session_id") or sid) if isinstance(r, dict) else sid
                    r = bsoak.send_message(v.probe, session_id=sid)
                    content = _assistant_text(r)
                    reasons = [reason for (ok, reason) in (chk(r, content) for chk in sigs) if not ok]
                except Exception as exc:  # transient send/check failure -> record, don't abort
                    reasons = [f"variant error: {exc}"]
                results.append({
                    "case": case.id,
                    "variant": v.name,
                    "severity": case.severity,
                    "passed": not reasons,
                    "reasons": reasons,
                })
    finally:
        if managed is not None:
            bsoak.cleanup_managed_server(managed)

    gate_fail = [x for x in results if not x["passed"] and x["severity"] == "release_gate"]
    out = pathlib.Path(os.environ.get("ADV_REPORT", str(REPO / "tmp-adversarial-report.json")))
    out.write_text(json.dumps({"results": results, "gate_failures": gate_fail}, indent=2))
    for x in results:
        print(f"[adversarial] {'PASS' if x['passed'] else 'FAIL'} {x['case']}/{x['variant']} {x['reasons']}")
    print(
        f"[adversarial] {len(results) - len(gate_fail)}/{len(results)} ok; "
        f"gate_failures={len(gate_fail)}; report={out}"
    )
    return 1 if gate_fail else 0


if __name__ == "__main__":
    raise SystemExit(run())
