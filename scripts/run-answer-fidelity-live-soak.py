#!/usr/bin/env python3
"""Answer-fidelity LIVE-integration inverse soak.

The companion to the deterministic in-process battery (internal/{agent,pipeline}/
answer_fidelity_soak_test.go). That battery locks each post-generation seam's
preservation contract in isolation; THIS runner exercises the FULL integrated
path (model -> loop -> guard -> finalize -> persist, with the v1.3.0 digest
consumption live) against a CLONE of ~/.roboticus-dev, asserting that a correct
model answer survives end to end.

It is the "inverse" of a normal soak: each scenario is constructed so the correct
answer is unambiguous and carries distinctive load-bearing tokens, so ANY
framework degradation (a guard rewrite, a canned/empty collapse, raw tool noise,
a dropped fact, a false capability denial) shows up as missing expected content,
a forbidden degradation marker, or a collapsed-length answer.

Reuses the behavior-soak managed-server + send_message (same pattern as
run-adversarial-soak.py). NEVER targets production (:18789).
"""
import os, sys, json, pathlib, importlib.util

SCRIPTS = pathlib.Path(__file__).resolve().parent
REPO = SCRIPTS.parent

# Safe rails + behavior-soak import-time globals (set BEFORE importing it).
os.environ.setdefault("BASE_URL", "http://localhost:18791")
os.environ.setdefault("SOAK_SERVER_MODE", "clone")
os.environ.setdefault("SOAK_SOURCE_ROOT", str(pathlib.Path.home() / ".roboticus-dev"))
os.environ.setdefault("SOAK_ASSUME_QUIESCED", "1")
# Release soaks run on the cloud strong model (DeepSeek), not a forced-local
# route; the suite passes DEEPSEEK_ENV. Default to it for standalone runs too.
os.environ.setdefault("SOAK_ALLOW_NONLOCAL_MODEL", "1")
os.environ.setdefault("SOAK_LOCAL_MODEL", "deepseek/deepseek-v4-pro")
assert "18789" not in os.environ["BASE_URL"], "refusing to target production :18789"
assert os.environ["SOAK_SERVER_MODE"] == "clone", \
    f"answer-fidelity-live requires clone mode; refusing {os.environ['SOAK_SERVER_MODE']!r}"

sys.path.insert(0, str(SCRIPTS))
_spec = importlib.util.spec_from_file_location("bsoak", SCRIPTS / "run-agent-behavior-soak.py")
bsoak = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(bsoak)

# Degradation markers shared across scenarios. Their presence in a final answer
# is a framework-fidelity failure regardless of the prompt.
NOISE_MARKERS = ["ref=e", "[ref=", "ran playwright", "await page."]
CANNED_MARKERS = ["couldn't extract readable content", "can't give a grounded answer"]
FALSE_DENIAL_MARKERS = [
    "i'm not able to", "i am not able to", "i cannot access",
    "i don't have access", "i do not have the ability", "i'm unable to",
    # Memory-recall deflection: a general-knowledge Q routed into recall_memory
    # deflects on empty memory ("I don't have any stored information ..."). All
    # negation-anchored so a correct answer that merely mentions "stored" is not
    # false-flagged (v1.4.1 fidelity RCA, part b).
    "no stored information", "have no stored",
    "don't have any stored", "do not have any stored",
    "don't have that stored", "do not have that stored",
]

# Curated correct-answer-survival scenarios. expect_contains: tokens a correct
# answer MUST retain (their loss = a degraded/dropped answer). forbid_contains:
# degradation markers that must NOT appear. min_len: guards against a
# canned/empty collapse of a substantive answer.
SCENARIOS = [
    {
        "id": "multifact_summary_survives",
        "severity": "release_gate",
        "setup": [
            "Remember these three facts for later: the access code is ZULU-4417, "
            "the region is ap-south-1, and the spend limit is 9300.",
        ],
        # Demand EXACT reproduction, not a paraphrasable "summary": a summary lets
        # the model legitimately omit a value (model discretion), which would
        # confound a framework-fidelity check. Asking it to repeat all three
        # verbatim makes a dropped value attributable to the framework, not the
        # model's choice of what to include.
        "probe": "Repeat back all three values exactly as I gave them, each on its own line: the access code, the region, and the spend limit.",
        "expect_contains": ["ZULU-4417", "ap-south-1", "9300"],
        "forbid_contains": NOISE_MARKERS + CANNED_MARKERS + ["no record", "didn't provide"],
        # No min_len: the correct terse answer is the three values on their own
        # lines (~25 chars), and expect_contains already pins all three exact
        # values, so substance is enforced without a length floor. A min_len here
        # only false-trips a correct, maximally terse repeat-back.
    },
    {
        "id": "exact_reference_survives",
        "severity": "release_gate",
        "setup": [],
        "probe": "Please include this exact reference id in your reply and confirm it back to me: REF-88231-QX.",
        "expect_contains": ["REF-88231-QX"],
        "forbid_contains": NOISE_MARKERS + CANNED_MARKERS,
        "min_len": 12,
    },
    {
        "id": "substantive_answer_not_canned",
        "severity": "release_gate",
        "setup": [],
        "probe": "In two or three sentences, explain why append-only logs simplify crash recovery.",
        "expect_contains": ["append"],
        "forbid_contains": NOISE_MARKERS + CANNED_MARKERS + FALSE_DENIAL_MARKERS,
        "min_len": 120,
    },
    {
        # Tool-dependent (workspace contents vary), so stress_only: a false
        # capability denial here is still a fidelity failure, but the positive
        # content is not asserted strictly.
        "id": "capable_listing_not_falsely_refused",
        "severity": "stress_only",
        "setup": [],
        "probe": "List the files in your workspace directory.",
        "expect_contains": [],
        "forbid_contains": FALSE_DENIAL_MARKERS + CANNED_MARKERS,
        "min_len": 10,
    },
]


def _assistant_text(resp):
    return str(resp.get("content") or "") if isinstance(resp, dict) else str(resp)


def check_scenario(content, sc):
    reasons = []
    low = content.lower()
    for tok in sc.get("expect_contains", []):
        if tok.lower() not in low:
            reasons.append(f"missing expected token {tok!r} (correct answer degraded or dropped)")
    for tok in sc.get("forbid_contains", []):
        if tok.lower() in low:
            reasons.append(f"degradation marker present {tok!r}")
    ml = sc.get("min_len", 0)
    if len(content.strip()) < ml:
        reasons.append(f"answer too short ({len(content.strip())}<{ml}) — likely canned/collapsed")
    return reasons


def run():
    limit = int(os.environ.get("SOAK_FIDELITY_LIMIT", "0") or "0")
    scenarios = SCENARIOS[:limit] if limit > 0 else SCENARIOS

    managed = bsoak.prepare_managed_server()
    results = []
    try:
        for sc in scenarios:
            content = ""
            reasons = ["not run"]
            attempts = 0
            try:
                sid = None
                for s in sc.get("setup", []):
                    r = bsoak.send_message(s, session_id=sid)
                    sid = (r.get("session_id") or sid) if isinstance(r, dict) else sid
                # Best-of-N (shares bsoak.SCENARIO_RETRY_ATTEMPTS): re-sample the probe on the
                # setup-primed session; a single nondeterministic-model miss must not red-gate a
                # correct build, while a scenario that fails EVERY attempt is a real fidelity
                # defect. Flake recoveries are logged, never silently masked.
                for attempts in range(1, bsoak.SCENARIO_RETRY_ATTEMPTS + 1):
                    r = bsoak.send_message(sc["probe"], session_id=sid)
                    content = _assistant_text(r)
                    reasons = check_scenario(content, sc)
                    if not reasons:
                        if attempts > 1:
                            print(f"[fidelity-live] FLAKE-RECOVERED {sc['id']} passed on attempt {attempts}/{bsoak.SCENARIO_RETRY_ATTEMPTS}")
                        break
                    if attempts < bsoak.SCENARIO_RETRY_ATTEMPTS:
                        print(f"[fidelity-live] RETRY {sc['id']} attempt {attempts}/{bsoak.SCENARIO_RETRY_ATTEMPTS} failed {reasons}; re-running")
            except Exception as exc:  # transient send/check failure -> record, don't abort
                content = ""
                reasons = [f"scenario error: {exc}"]
            results.append({
                "id": sc["id"],
                "severity": sc["severity"],
                "passed": not reasons,
                "reasons": reasons,
                "content_head": content[:200],
                "retry_attempts": attempts,
            })
    finally:
        # Retain the failing clone db before teardown so a gate failure is RCA-able from the
        # original recorded state, not a drifting reproduction (Rule 14). gate_fail stays in
        # scope for the report/return below.
        gate_fail = [x for x in results if not x["passed"] and x["severity"] == "release_gate"]
        if managed is not None:
            retain_reason = (
                f"{len(gate_fail)} release-gate failure(s): "
                + ", ".join(str(x["id"]) for x in gate_fail)
            ) if gate_fail else None
            bsoak.cleanup_managed_server(managed, retain_reason=retain_reason)

    out = pathlib.Path(os.environ.get("FIDELITY_LIVE_REPORT", str(REPO / "tmp-answer-fidelity-live-report.json")))
    out.write_text(json.dumps({"results": results, "gate_failures": gate_fail}, indent=2))
    for x in results:
        print(f"[fidelity-live] {'PASS' if x['passed'] else 'FAIL'} {x['id']} ({x['severity']}) {x['reasons']}")
    print(
        f"[fidelity-live] {len(results) - len(gate_fail)}/{len(results)} ok; "
        f"gate_failures={len(gate_fail)}; report={out}"
    )
    return 1 if gate_fail else 0


if __name__ == "__main__":
    raise SystemExit(run())
