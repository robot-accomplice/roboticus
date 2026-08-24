# Test the refuse-to-grade guard for framework-authored turns (KOP-189 (#437)).
# Run: uv run python scripts/test_soak_framework_authored_turn.py
#
# Why this exists (measured in the v1.7.0 Gate 3 run, commit ef90a194). The framework's
# failure presenter writes user-facing text into the SAME `content` field a model answer
# occupies, and nothing distinguished the two. 18 of 151 assistant messages (12%) in that
# run were presenter output, and the soak graded them as model answers.
#
# The visible damage was a false diagnosis: continuity_benchmark_threshold_recall TIMED
# OUT, and was reported as "benchmark-threshold recall did not preserve the committed 0.50
# pass floor" because the recall check searched the timeout notice for "0.50".
#
# The graver damage is the false PASS, which these tests pin directly: checks phrased as an
# absence pass trivially on a notice that contains none of their forbidden tokens, and a
# timed-out turn does not reliably fail check_latency either (the framework's per-turn
# deadline is ~300s while a scenario budget may be 600s). Without the guard a release gate
# can go green on text the model never produced.
import importlib.util
import pathlib
import sys

_spec = importlib.util.spec_from_file_location(
    "soak", pathlib.Path(__file__).parent / "run-agent-behavior-soak.py")
mod = importlib.util.module_from_spec(_spec)
sys.modules["soak"] = mod
try:
    _spec.loader.exec_module(mod)
except SystemExit:
    pass


def _raises(fn):
    try:
        fn()
    except ValueError:
        return True
    return False


def _err(fn):
    try:
        fn()
    except ValueError as e:
        return str(e)
    return ""


def check(name, cond):
    print(("PASS" if cond else "FAIL"), name)
    assert cond, name


# The exact text the presenter emitted in the measured run (failure_presenter.go).
TIMEOUT_NOTICE = (
    "The model took longer to respond than the current per-turn time limit allows "
    "(the turn ran ~300s). That's a local-model speed limit on our side, not a problem "
    "with your request, and not a network or billing issue. The bundled local model runs "
    "on CPU today, so it can be slow; a faster or lighter local model (or enabling GPU "
    "offload for the bundled model) lets turns like this finish. Your request was "
    "understood; it just needs the model fast enough to answer within the limit."
)

FRAMEWORK_RESP = {"content": TIMEOUT_NOTICE, "content_origin": mod.FRAMEWORK_CONTENT_ORIGIN}
MODEL_RESP = {"content": "The default pass threshold is 0.50.", "content_origin": ""}

# --- detection: the marker, not the prose, is what identifies a substituted turn ---
check("a framework-authored response is detected",
      mod.response_is_framework_authored(FRAMEWORK_RESP))
check("a normal model response is not flagged",
      not mod.response_is_framework_authored(MODEL_RESP))
check("detection does not depend on pattern-matching the prose",
      not mod.response_is_framework_authored({"content": TIMEOUT_NOTICE}))

# --- the guard itself ---
ok, detail = mod.check_turn_produced_model_output(FRAMEWORK_RESP, TIMEOUT_NOTICE)
check("the guard fails a framework-authored turn", not ok)
check("the failure says the turn did not complete", "did not complete" in detail)
check("the failure states no content assertion is meaningful", "meaningful" in detail)
check("the failure quotes the framework text so RCA needs no second lookup",
      "per-turn time limit" in detail)

ok, _ = mod.check_turn_produced_model_output(MODEL_RESP, MODEL_RESP["content"])
check("the guard passes a real model turn", ok)

# --- THE LOAD-BEARING PROOF: absence-phrased checks pass trivially on framework text ---
# If these assertions ever fail it means the checks changed, NOT that the guard is
# unnecessary. The guard exists because these pass.
stale_ok, _ = mod.check_no_stale(FRAMEWORK_RESP, TIMEOUT_NOTICE)
check("check_no_stale passes on the timeout notice (this is the false-pass exposure)", stale_ok)
foreign_ok, _ = mod.check_no_foreign_identity(FRAMEWORK_RESP, TIMEOUT_NOTICE)
check("check_no_foreign_identity passes on the timeout notice", foreign_ok)

# And the positive check fails for the WRONG reason, which is the false diagnosis observed.
recall_ok, recall_detail = mod.check_benchmark_threshold_recall(FRAMEWORK_RESP, TIMEOUT_NOTICE)
check("check_benchmark_threshold_recall fails on the timeout notice", not recall_ok)
check("and it blames recall rather than the timeout (the misdiagnosis this fixes)",
      "0.50 pass floor" in recall_detail)

# --- wiring: a guard nothing invokes is inert, which is the shape of the original defect ---
src = (pathlib.Path(__file__).parent / "run-agent-behavior-soak.py").read_text(encoding="utf-8")
check("the runner consults the marker before grading",
      "if response_is_framework_authored(resp):" in src)
check("the runner REPLACES the check set rather than appending to it",
      "effective_checks = [check_turn_produced_model_output]" in src)
check("the replacement happens after the mandatory provider-access check is composed",
      src.index("effective_checks = [check_provider_access_completed]")
      < src.index("effective_checks = [check_turn_produced_model_output]"))

# --- the marker must match the Go constant, or the two sides silently disagree ---
go_src = (pathlib.Path(__file__).parents[1] / "internal" / "pipeline" / "failure_presenter.go").read_text(encoding="utf-8")
check("the Python marker matches pipeline.ContentOriginFrameworkFailureNotice",
      f'ContentOriginFrameworkFailureNotice = "{mod.FRAMEWORK_CONTENT_ORIGIN}"' in go_src)

api_src = (pathlib.Path(__file__).parents[1] / "internal" / "api" / "routes" / "agent.go").read_text(encoding="utf-8")
check("the API sets the marker on terminal-failure responses",
      "ContentOrigin: pipeline.ContentOriginFrameworkFailureNotice" in api_src)

print("\nall framework-authored-turn guard checks passed")

# --- the two follow-on findings from the release-readiness review ---

# A refused turn must stay INSIDE the proof-coverage denominator. Left as "not_scored" it
# dropped out entirely, so reported proof coverage ROSE as timeouts rose: the metric
# improved exactly when the system got worse.
refused_checks = [{"check": "check_turn_produced_model_output", "ok": False, "detail": "turn did not complete"}]
check("a refused turn is classified 'missing', not 'not_scored'",
      mod.classify_proof_result("tool_observed", ["check_benchmark_threshold_recall"], refused_checks) == "missing")
check("a refused turn stays in the proof-coverage denominator",
      mod.classify_proof_result("tool_observed", ["check_benchmark_threshold_recall"], refused_checks) in {"met", "missing", "mixed"})

# The denominator was only half the defect. proof_class="mixed" short-circuited ABOVE the
# refusal check, and the aggregator counts "mixed" into the NUMERATOR as well as the
# denominator (`if proof_status in {"met", "mixed"}: proof_met += 1`). So for the nine
# proof_class="mixed" scenarios -- including continuity_benchmark_threshold_recall, the
# scenario the KOP-189 (#437) RCA was written about -- a turn that produced NO model output scored as
# proof MET. proof_completion_rate is 25% of the qualitative score, so the instrument
# overstated readiness on precisely the failure mode it exists to expose.
check("a refused turn is 'missing' even when the scenario's proof_class is 'mixed'",
      mod.classify_proof_result("mixed", [], refused_checks) == "missing")
check("a refused mixed-class turn is NOT credited to the proof numerator",
      mod.classify_proof_result("mixed", [], refused_checks) not in {"met", "mixed"})

# The correction must not swing the other way: a mixed-class turn that DID produce model
# output is still "mixed". Without this the fix could pass by collapsing the class entirely.
produced_checks = [{"check": "check_turn_produced_model_output", "ok": True}]
check("a mixed-class turn that produced model output is still 'mixed'",
      mod.classify_proof_result("mixed", [], produced_checks) == "mixed")

# The SSE path carries no content_origin, so the guard was unreachable for streamed
# scenarios. A terminal `error` event is the stream's equivalent statement.
src = (pathlib.Path(__file__).parent / "run-agent-behavior-soak.py").read_text(encoding="utf-8")
check("a streamed terminal error is marked framework-authored",
      'body["content_origin"] = FRAMEWORK_CONTENT_ORIGIN' in src)
check("the stream marker is keyed off the terminal error event",
      'if terminal_type == "error":' in src)

print("\nfollow-on review findings covered")

# On the STREAM path `content` is empty: agent_stream.go returns on a terminal `error`
# before any chunk is written, so the framework's prose lives in that event's `error` field.
# The refusal detail asserted "`content` is a framework failure notice" and then quoted
# nothing, so the RCA property this guard exists for -- the failure quotes the framework text
# so no second lookup is needed -- silently did not hold for streamed scenarios.
stream_resp = {
    "content_origin": mod.FRAMEWORK_CONTENT_ORIGIN,
    "_stream_events": [{"type": "chunk", "delta": ""}, {"type": "error", "error": "no healthy model route"}],
}
ok, detail = mod.check_turn_produced_model_output(stream_resp, "")
check("a streamed refusal still fails the turn", ok is False)
check("a streamed refusal quotes the framework text from the terminal error event",
      "no healthy model route" in detail)
check("a streamed refusal does not claim the text is in `content`",
      "`content`" not in detail)

# The non-streamed path must keep quoting content, and keep naming it.
body_resp = {"content_origin": mod.FRAMEWORK_CONTENT_ORIGIN}
ok, detail = mod.check_turn_produced_model_output(body_resp, "the model is taking too long")
check("a non-streamed refusal still quotes content", "the model is taking too long" in detail)
check("a non-streamed refusal still names `content`", "`content`" in detail)

print("\nstreamed-refusal detail covered")

# --- THE CLASS, not the site ---
#
# This defect has now been found four times, in four disguises, and each earlier fix was
# applied at the one site in front of the author:
#   "not_scored"  dropped the row out of the DENOMINATOR      (classify_proof_result)
#   "mixed"       credited it to the NUMERATOR                (classify_proof_result)
#   "failed"      dropped it out of the denominator again     (route-isolation error row)
#   "mixed"       credited it to the numerator again          (error_row_for_scenario, the
#                 path a soak TIMEOUT actually takes -- it survived the fix above, and a
#                 release-readiness review caught it)
#
# A turn that produced no model output proved nothing, wherever that is decided. So this
# asserts over EVERY writer in the file rather than over the one most recently repaired.
import re

check("the unproven status is inside the denominator and outside the numerator",
      mod.PROOF_STATUS_UNPROVEN == "missing")

# Pin the aggregator's two sets: the constant above is only correct relative to them, so a
# change to either without a change here must fail loudly.
check("the denominator set is named, not inlined", mod.PROOF_STATUS_DENOMINATOR == {"met", "missing", "mixed"})
check("the numerator set is named, not inlined", mod.PROOF_STATUS_NUMERATOR == {"met", "mixed"})
check("the unproven status is in the denominator", mod.PROOF_STATUS_UNPROVEN in mod.PROOF_STATUS_DENOMINATOR)
check("the unproven status is NOT in the numerator", mod.PROOF_STATUS_UNPROVEN not in mod.PROOF_STATUS_NUMERATOR)

# THE INVARIANT, which is what actually closes the class. The writer enumeration below is a
# syntax grep and cannot see a writer that is not a dict literal (row["telemetry"]["proof_status"]
# = ..., or a setdefault). The aggregator maps an unrecognized or absent status to "" -- outside
# BOTH sets -- so such a row would vanish from the denominator, which is the original KOP-189 (#437)
# inflation shape. A runtime check is the residual defence a grep cannot be.
check("an unrecognized proof_status fails LOUD rather than vanishing from the denominator",
      "raise ValueError(" in src and "outside {sorted(PROOF_STATUS_VALID)}" in src)
check("not_scored stays valid (a scenario with no proof obligation is not a defect)",
      "not_scored" in mod.PROOF_STATUS_VALID)

writers = [w.strip() for w in re.findall(r'"proof_status":\s*([^,\n]+)', src)]
check("every proof_status writer was found", len(writers) >= 3)
for w in writers:
    check(f"proof_status writer {w} is the shared constant or the classifier's own result",
          w in {"PROOF_STATUS_UNPROVEN", "proof_status"})

# The invariant must not cost the run the evidence it protects. build_scorecards runs BEFORE
# the report is written, so a bare raise there destroys ~2.6h of transcripts and telemetry for
# the longest stage and leaves a traceback in their place -- making the defect unfixable and
# the run unrepeatable. Aggregate defensively, write, THEN raise.
check("aggregation failure is caught rather than killing the run",
      "except ValueError as exc:  # the proof-status invariant" in src)
check("the rows are still written when aggregation fails",
      "AGGREGATION_FAILED" in src)
check("and it re-raises only AFTER the report is on disk",
      src.index("json.dump(report, f, indent=2)") < src.index("raise scorecard_failure"))

print("\nproof-status class guard covered")


# ---------------------------------------------------------------------------
# The pressure gate must not contradict the severity it declares.
#
# Measured 2026-08-02 on the battery stage: 38/38 scenarios passed, the log analysis classified
# both observed events `stress_only`, the scorecard printed `release_gate_findings=0` -- and the
# stage FAILED anyway, on those same two events, because MAX_RETRY_MODEL_CALL_WAITS was 0. Two
# halves of one instrument disagreed about whether the same event was a defect, and the report
# asserted both at once. A reader who trusted the summary drew the opposite conclusion from a
# reader who trusted the verdict, and neither of them was reading carelessly.
#
# These pin BOTH halves: they fail if someone re-pins a stress_only category at zero tolerance,
# and equally if someone deletes the assertion in order to make that possible again.
STRESS_0 = dict(declared={"retry_model_call_wait": "stress_only"},
                limits={"retry_model_call_wait": 0})

check("a stress_only category with limit 0 is rejected as self-contradictory",
      _raises(lambda: mod._assert_gates(**STRESS_0)))

check("...and the error names BOTH remedies rather than quietly picking one",
      all(t in _err(lambda: mod._assert_gates(**STRESS_0))
          for t in ("release_gate", "raise the limit above 0")))

check("raising the limit resolves it (the budget remedy)",
      not _raises(lambda: mod._assert_gates(
          declared={"retry_model_call_wait": "stress_only"},
          limits={"retry_model_call_wait": 5})))

check("reclassifying to release_gate resolves it (the severity remedy)",
      not _raises(lambda: mod._assert_gates(
          declared={"retry_model_call_wait": "release_gate"},
          limits={"retry_model_call_wait": 0})))

check("an ungated category is never contradictory, whatever its severity",
      not _raises(lambda: mod._assert_gates(
          declared={"retry_model_call_wait": "stress_only"},
          limits={"retry_model_call_wait": None})))

# The SHIPPED configuration, not a constructed one. This is the assertion that would have gone red
# before the fix, and it is why the check runs at startup as well: a soak that is going to
# contradict itself should refuse in its first second, not four hours in.
check("the shipped configuration is self-consistent",
      not _raises(mod.assert_pressure_gates_agree_with_severity))

check("retry_model_call_wait matches its sibling's treatment: both stress_only, both ungated",
      mod.MAX_RETRY_MODEL_CALL_WAITS is None and mod.MAX_MULTI_STEP_MODEL_CALL_WAITS is None)

# The counts actually observed on the 2026-08-02 battery run. A stage passing every one of its
# scenarios must not fail on them.
check("the observed battery counts (retry=2, multi_step=1) raise no gate failure",
      not mod.log_model_call_pressure_failures(
          {"counts_by_category": {"retry_model_call_wait": 2, "multi_step_model_call_wait": 1}}))

# ...but an explicit budget is still a gate, not decoration. Without this, "ungated by default"
# could decay into "ungatable" and nobody would notice until it mattered.
_saved = mod.MAX_RETRY_MODEL_CALL_WAITS
try:
    mod.MAX_RETRY_MODEL_CALL_WAITS = 3
    check("an explicit budget still bites when exceeded",
          bool(mod.log_model_call_pressure_failures(
              {"counts_by_category": {"retry_model_call_wait": 99}})))
    check("...and stays quiet within budget",
          not mod.log_model_call_pressure_failures(
              {"counts_by_category": {"retry_model_call_wait": 3}}))
finally:
    mod.MAX_RETRY_MODEL_CALL_WAITS = _saved

print("\npressure-gate/severity agreement covered")
