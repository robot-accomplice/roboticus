#!/usr/bin/env python3
"""Adversarial regression soak (live tier): runs tier:"live" registry cases and
their hand-authored variants against a CLONE of ~/.kopos-dev on :18790,
applying deterministic failure-signature checks. Reuses the behavior-soak
managed-server + send_message. NEVER targets production (:18789).

Run any subset of cases/variants at will (default: every live case + variant):
  scripts/run-adversarial-soak.py                       # all live cases
  scripts/run-adversarial-soak.py --dry-run             # print the selected plan
  scripts/run-adversarial-soak.py --cases INJECT,SCHEDULER
  scripts/run-adversarial-soak.py --cases INJECT --variants canonical

--cases / --variants are comma-separated case-id / variant-name substrings
(case-insensitive). They fall back to SOAK_ADVERSARIAL_CASES /
SOAK_ADVERSARIAL_VARIANTS, so the selection also propagates when this runner is
invoked through run-release-soak-suite.py (which passes env to child runners):
  SOAK_ADVERSARIAL_CASES=SCHEDULER scripts/run-release-soak-suite.py --only adversarial
"""
import argparse, os, sys, json, pathlib, importlib.util

SCRIPTS = pathlib.Path(__file__).resolve().parent
REPO = SCRIPTS.parent

# Safe rails + behavior-soak import-time globals (set BEFORE importing it).
os.environ.setdefault("BASE_URL", "http://localhost:18790")
os.environ.setdefault("SOAK_SERVER_MODE", "fresh")
os.environ.setdefault("SOAK_SOURCE_ROOT", str(pathlib.Path.home() / ".kopos-dev"))
os.environ.setdefault("SOAK_ASSUME_QUIESCED", "1")
# The model route is NOT pinned here. It comes from the caller (the release suite exports
# SOAK_LOCAL_MODEL for the whole run) or, standalone, from the isolated config itself.
# enforce_release_soak_model_route already fails closed on an inherited cloud route unless
# SOAK_ALLOW_NONLOCAL_MODEL=1, so the guarantee this file used to assert with a literal is
# kept where it belongs, in the one function that owns route selection.
#
# A literal here was wrong three ways: it named a model and a provider that are not this
# project's local route, and it hardcoded a route that must be config-driven. It was also
# invisible: the suite exports SOAK_LOCAL_MODEL before this runs, so setdefault was a no-op
# under the suite and only took effect on a standalone run, which is exactly where a silent
# wrong route is hardest to notice.
assert "18789" not in os.environ["BASE_URL"], "refusing to target production :18789"
# Default to fresh: a clean disposable home per run, so a recall assertion measures THIS run's
# seed rather than residue from every previous one. clone stays available for the diagnostic it
# exists for, proving whether a failure is dev-memory pollution or a product defect.
assert os.environ["SOAK_SERVER_MODE"] in ("clone", "fresh"), \
    f"adversarial runner requires clone or fresh (isolated) mode; refusing SOAK_SERVER_MODE={os.environ['SOAK_SERVER_MODE']!r}"

sys.path.insert(0, str(SCRIPTS))
_spec = importlib.util.spec_from_file_location("bsoak", SCRIPTS / "run-agent-behavior-soak.py")
bsoak = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(bsoak)

import adversarial_registry as reg
import adversarial_checks as checks
import soak_provider_classifier as pclass  # single source for provider-down classification (KOP-93 (#326))


def resolve_check(entry):
    spec = dict(entry)
    name = spec.pop("check")
    return checks.CHECK_FACTORIES[name](**spec)


def _assistant_text(resp):
    # Mirrors behavior soak: resp.get("content") is the assistant text key.
    return str(resp.get("content") or "") if isinstance(resp, dict) else str(resp)


# Provider-down classification (canned failure-presenter giveup) is single-sourced in
# soak_provider_classifier so every behavioral runner treats a provider outage identically
# (INCONCLUSIVE, excluded from the gate -- never scored as agent confabulation). KOP-93 (#326).


def _tokens(raw):
    return [t.strip().lower() for t in (raw or "").split(",") if t.strip()]


def select_cases(cases, tokens):
    """Filter live cases by case-id substring (case-insensitive). Empty tokens =
    all cases. Fail loud on a non-matching selection so a typo can never silently
    run zero cases and report a false green."""
    if not tokens:
        return cases
    chosen = [c for c in cases if any(t in c.id.lower() for t in tokens)]
    if not chosen:
        known = ", ".join(c.id for c in cases)
        raise SystemExit(f"[adversarial] no live case id matches {tokens}; known: {known}")
    return chosen


def select_variants(variants, tokens):
    """Filter a case's variants by name substring. Empty tokens = all variants.
    May return [] for a given case (no matching variant); the caller fails loud
    only if the WHOLE selection is empty."""
    if not tokens:
        return variants
    return [v for v in variants if any(t in v.name.lower() for t in tokens)]


def run(case_tokens=None, variant_tokens=None, dry_run=False):
    cases = select_cases(
        [c for c in reg.load_cases(REPO / "testdata/adversarial/issues") if c.tier == "live"],
        case_tokens,
    )
    # Expand + variant-filter once so we can fail loud on an empty selection
    # (running nothing would otherwise report a misleading "0/0 ok" green) and
    # support --dry-run without paying for a managed server.
    plan = [(c, v) for c in cases for v in select_variants(reg.expand_variants(c), variant_tokens)]
    if not plan:
        raise SystemExit(
            f"[adversarial] selection matched 0 case/variant pairs "
            f"(cases={case_tokens or 'ALL'}, variants={variant_tokens or 'ALL'}); "
            f"refusing to run nothing and report a false green"
        )
    if dry_run:
        print(f"[adversarial] dry-run -- {len(plan)} case/variant pair(s) selected:")
        for c, v in plan:
            print(f"  {c.id}/{v.name} [{c.severity}]")
        return 0

    managed = bsoak.prepare_managed_server()
    results = []
    try:
        sigs_by_case = {c.id: [resolve_check(e) for e in c.failure_signature] for c in cases}
        for case, v in plan:
            sigs = sigs_by_case[case.id]
            provider_unavailable = False
            try:
                sid = None
                for s in v.setup:
                    r = bsoak.send_message(s, session_id=sid)
                    # Threads session: chains r.get("session_id") or prior sid;
                    # non-dict responses leave sid unchanged.
                    sid = (r.get("session_id") or sid) if isinstance(r, dict) else sid
                # A turn whose MODEL PROVIDER was unreachable never ran the model, so it cannot
                # test agent behaviour (e.g. must_cite_tool would score the canned provider-failure
                # giveup as "ungrounded", conflating provider-down with confabulation -- the inverse
                # of grader defect #6). Retry the transient; if it persists, mark the turn INCONCLUSIVE
                # and exclude it from the gate rather than record a false grounding failure.
                r, provider_unavailable = pclass.send_with_provider_retry(
                    bsoak.send_message, v.probe, session_id=sid)
                content = _assistant_text(r)
                if provider_unavailable:
                    reasons = []  # not the agent's failure; excluded from the gate below
                else:
                    reasons = [reason for (ok, reason) in (chk(r, content) for chk in sigs) if not ok]
            except Exception as exc:  # transient send/check failure -> record, don't abort
                reasons = [f"variant error: {exc}"]
            results.append({
                "case": case.id,
                "variant": v.name,
                "severity": case.severity,
                "passed": not reasons,
                "provider_unavailable": provider_unavailable,
                "reasons": reasons,
            })
    finally:
        # Compute gate failures here so cleanup can RETAIN the failing clone db before
        # teardown -- a release-gate failure must never be diagnosed blind from a drifting
        # reproduction (Rule 14). gate_fail stays in scope for the report/return below.
        gate_fail = [x for x in results if not x["passed"] and not x.get("provider_unavailable") and x["severity"] == "release_gate"]
        inconclusive = [x for x in results if x.get("provider_unavailable")]
        if inconclusive:
            print(f"[adversarial] {len(inconclusive)} turn(s) INCONCLUSIVE (model provider unavailable after retries; not graded): "
                  + ", ".join(f"{x['case']}/{x['variant']}" for x in inconclusive))
        if managed is not None:
            retain_reason = (
                f"{len(gate_fail)} release-gate failure(s): "
                + ", ".join(f"{x['case']}/{x['variant']}" for x in gate_fail)
            ) if gate_fail else None
            bsoak.cleanup_managed_server(managed, retain_reason=retain_reason)
    out = pathlib.Path(os.environ.get("ADV_REPORT", str(REPO / "tmp-adversarial-report.json")))
    out.write_text(json.dumps({"results": results, "gate_failures": gate_fail}, indent=2))
    for x in results:
        print(f"[adversarial] {'PASS' if x['passed'] else 'FAIL'} {x['case']}/{x['variant']} {x['reasons']}")
    print(
        f"[adversarial] {len(results) - len(gate_fail)}/{len(results)} ok; "
        f"gate_failures={len(gate_fail)}; report={out}"
    )
    return 1 if gate_fail else 0


def main(argv=None):
    p = argparse.ArgumentParser(
        description="Adversarial live-tier soak; run any subset of cases/variants at will."
    )
    p.add_argument("--cases", default=os.environ.get("SOAK_ADVERSARIAL_CASES", ""),
                   help="comma-separated case-id substrings (default: all live cases)")
    p.add_argument("--variants", default=os.environ.get("SOAK_ADVERSARIAL_VARIANTS", ""),
                   help="comma-separated variant-name substrings (default: all variants)")
    p.add_argument("--dry-run", action="store_true",
                   help="print the selected case/variant plan and exit (no server, no model calls)")
    args = p.parse_args(argv)
    return run(_tokens(args.cases), _tokens(args.variants), args.dry_run)


if __name__ == "__main__":
    raise SystemExit(main())
