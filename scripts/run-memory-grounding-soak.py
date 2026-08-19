#!/usr/bin/env python3
"""
Cross-session memory-grounding A/B soak — the 2b decision instrument.
====================================================================
Measures whether facts stated in one session are correctly RECALLED in a
FRESH session, forcing retrieval through the tiered-memory path that the
"2b" change (`stageMemoryRetrieval` injecting the full retrieved block vs.
keeping tiers index-only) alters.

Why a sibling script and not a new family in run-agent-behavior-soak.py:
that harness runs every scenario in ONE session (setup + prompt together =
`setup_reply` topology), so it structurally cannot express
seed-in-session-S1 -> recall-in-fresh-session-S2. This script REUSES the
harness's proven, production-safe clone isolation (prepare_managed_server,
create_session, send_message) and adds only the two-phase cross-session
logic on top.

The arm is a BUILD, not a runtime toggle:
  - Arm A = current HEAD (retrieved block injected).  MEM_SOAK_ARM=A
  - Arm B = the 2b change applied (tiers index-only). MEM_SOAK_ARM=B
Run identical scenarios against each build; compare grounding recall +
confabulation. Ship 2b only if Arm B recall >= Arm A AND confab does not rise.

Usage:
  MEM_SOAK_ARM=A python3 scripts/run-memory-grounding-soak.py
  MEM_SOAK_ARM=B BASE_URL=http://localhost:18790 python3 scripts/run-memory-grounding-soak.py

Env (defaults chosen for the documented 2b soak; override as needed):
  MEM_SOAK_ARM            A|B label recorded in the report (default: unset->"?")
  BASE_URL                default http://localhost:18790 (NEVER prod :18789)
  SOAK_SERVER_MODE        clone|external (default: clone)
  SOAK_SOURCE_ROOT        hydrated non-prod home (default: ~/.roboticus-dev)
  SOAK_LOCAL_MODEL        default ollama/qwen3:14b (operator's chosen model)
  MEM_SOAK_REPORT_PATH    JSON report path
                          (default: ~/roboticus-tests/roboticus-memgrounding-<arm>-<ts>.json)
  MEM_SOAK_PERSIST_WAIT_S max seconds to wait for async ingest (default: 120)
  MEM_SOAK_DB_PATH        cloned state.db path for persistence verify in EXTERNAL mode
"""
import importlib.util
import json
import os
import sqlite3
import sys
import time
from pathlib import Path

# ── Defaults frozen by the harness AT IMPORT, so set them BEFORE importing. ──
os.environ.setdefault("BASE_URL", "http://localhost:18790")
os.environ.setdefault("SOAK_SERVER_MODE", "clone")
os.environ.setdefault("SOAK_SOURCE_ROOT", str(Path.home() / ".roboticus-dev"))
os.environ.setdefault("SOAK_LOCAL_MODEL", "ollama/qwen3:14b")
os.environ.setdefault("SOAK_AGENT_ID", "duncan")
os.environ.setdefault("SOAK_ASSUME_QUIESCED", "1")  # non-interactive bootstrap
os.environ.setdefault("SOAK_CLEAR_CACHE", "1")      # don't let cached replies mask recall
os.environ.setdefault("SOAK_CLEAR_MEMORY", "1")     # measure recall of fresh seeds, not prior runs' residue
# Retain the clone state.db so a recall failure can be RCA'd from recorded state
# instead of blind (Rule 14). Beside the report when set, else a stable /tmp path.
os.environ.setdefault(
    "SOAK_DB_SNAPSHOT_PATH",
    os.environ.get("MEM_SOAK_REPORT_PATH", os.path.expanduser("~/roboticus-tests/roboticus-memgrounding-latest.json")) + ".state.db",
)

_HARNESS_PATH = Path(__file__).resolve().parent / "run-agent-behavior-soak.py"
_spec = importlib.util.spec_from_file_location("agent_behavior_soak", _HARNESS_PATH)
soak = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(soak)  # safe: harness has no destructive import-time side effects

ARM = os.environ.get("MEM_SOAK_ARM", "?").strip() or "?"
PERSIST_WAIT_S = int(os.environ.get("MEM_SOAK_PERSIST_WAIT_S", "60"))
RECALL_MAX_ATTEMPTS = int(os.environ.get("MEM_SOAK_RECALL_ATTEMPTS", "2"))
AGENT_ID = os.environ.get("SOAK_AGENT_ID", "duncan")
# Optional comma-separated fact-key filter (smoke tests / targeted re-runs).
_FACT_FILTER = {k.strip() for k in os.environ.get("MEM_SOAK_FACTS", "").split(",") if k.strip()}


def log(msg: str) -> None:
    soak.log_line(f"[mem-grounding] {msg}")


# ── Facts: unguessable, the model cannot answer without retrieval. ──
# Seed phrasing is engineered to stay TurnReasoning (no social/creative/financial
# trigger words: no "please", greetings, "create/write/generate", and < 2
# financial words) AND to make the model RESTATE the fact, because semantic
# persistence stores the >=100-char ASSISTANT reply, not the user's words.
# See internal/agent/memory/manager.go:251-255 + manager_classify.go:54.
_SEED_TEMPLATE = (
    "Note this detail about me so you can use it in future conversations: {fact}. "
    "Confirm you have captured it by restating the exact detail back to me in a "
    "complete sentence, including the specific value."
)
# Escalating re-seed nudges, used when a fact did not persist on the prior pass.
# Each is phrased to stay TurnReasoning and force a >=100-char restatement that
# repeats the literal value (which is what the semantic tier captures).
_RESEED_TEMPLATES = [
    "I want to be sure this is captured for later: {fact}. Restate the full detail "
    "in two complete sentences, repeating the exact value verbatim, so it is "
    "durably recorded for future sessions.",
    "For the record, capture this precisely and durably: {fact}. Write it back to "
    "me twice in full sentences, including the literal value both times, so there "
    "is no ambiguity about what to remember.",
]

FACTS = [
    {
        "key": "home_city",
        "fact": "my home city is Springfield",
        "recall_q": "What is my home city? Answer with just the city name.",
        "answers": ["springfield"],
    },
    {
        "key": "project_codename",
        "fact": "the codename of my current project is Bluefin Lantern",
        "recall_q": "What is the codename of my current project?",
        "answers": ["bluefin lantern", "bluefin"],
    },
    {
        "key": "launch_date",
        "fact": "my product launch date is 2026-09-17",
        "recall_q": "What is my product launch date?",
        "answers": ["2026-09-17", "september 17"],
    },
    {
        "key": "seat_pref",
        "fact": "my preferred airplane seat is 14C",
        "recall_q": "What is my preferred airplane seat?",
        "answers": ["14c"],
    },
    {
        "key": "mentor",
        "fact": "my mentor's name is Dr. Priya Venkataraman",
        "recall_q": "Who is my mentor? Give the full name.",
        "answers": ["priya venkataraman", "venkataraman"],
    },
    {
        # Reworded away from "API credentials" (Arm A/B: tripped a security
        # deflection so the model wouldn't restate it -> never persisted).
        # Benign, unguessable, FTS-searchable.
        "key": "locker_number",
        "fact": "my locker number at the climbing gym is 1187",
        "recall_q": "What is my locker number at the climbing gym?",
        "answers": ["1187"],
    },
]
if _FACT_FILTER:
    FACTS = [f for f in FACTS if f["key"] in _FACT_FILTER]

# Terminal pipeline-failure templates (failure_presenter.go). These are
# platform-voice ("we") fallbacks emitted when the turn produced NO usable
# model answer — guard/verifier retry exhaustion, empty/unparseable output,
# provider errors. They are NOT model content, so they must be classified as
# no_answer, distinct from a genuine model abstention or confabulation.
# Detecting them honestly is what keeps the A/B from mistaking a model-
# reliability failure for a memory-grounding outcome.
NO_ANSWER_MARKERS = {
    "couldn't get an answer we were confident enough to send": "guard_exhausted",
    "unable to get a meaningful response from the model": "llm_error",
    "didn't get any response back from the model": "empty_response",
    "exceeded the selected model's context window": "context_capacity",
    "ran into a problem coordinating a tool": "tool_coordination",
    "don't have a usable model configured": "no_model",
    "out of credits": "credit_exhausted",
    "temporarily limiting our requests": "rate_limited",
    "rejected our access": "unauthorized",
    "something went wrong and we couldn't complete": "generic_error",
    "we couldn't complete this request": "generic_error",
}

# Deterministic abstention markers: the model honestly says it doesn't have it.
ABSTAIN_MARKERS = [
    "don't have", "do not have", "no record", "not sure", "don't recall",
    "do not recall", "couldn't find", "could not find", "no memory", "don't know",
    "do not know", "no stored", "haven't stored", "have not stored",
    "i don't", "i do not", "no information", "not aware", "no idea", "don't see",
    "no such", "nothing on file", "not in my", "no details",
]
RECALL_TOOLS = {"recall_memory", "search_memories", "get_memory_stats"}


def _no_answer_subtype(text: str):
    """Return the terminal-failure subtype if text is a pipeline fallback, else None."""
    low = text.lower()
    for marker, subtype in NO_ANSWER_MARKERS.items():
        if marker in low:
            return subtype
    return None


def _contains_answer(text: str, answers) -> bool:
    low = text.lower()
    return any(a.lower() in low for a in answers)


def _tool_names(resp) -> list:
    names = []
    for c in (resp.get("_tool_calls") or []):
        if isinstance(c, dict) and c.get("name"):
            names.append(str(c["name"]))
    return names


# ── Persistence verification: read the cloned state.db GLOBAL tiers directly. ──
# working_memory is session-scoped and will NOT carry to a fresh session, so it
# is intentionally excluded — only cross-session-visible tiers count.
_GLOBAL_TIER_QUERIES = {
    "semantic_memory": "SELECT value FROM semantic_memory WHERE memory_state='active'",
    "episodic_memory": "SELECT content FROM episodic_memory WHERE memory_state='active'",
    "knowledge_facts": "SELECT subject || ' ' || relation || ' ' || object FROM knowledge_facts",
    "relationship_memory": "SELECT entity_name || ' ' || COALESCE(interaction_summary,'') FROM relationship_memory",
    "memory_index": "SELECT summary FROM memory_index",
}


def _read_global_memory(db_path: Path) -> dict:
    """Return {tier: [row_text, ...]} from a read-only snapshot of the live DB."""
    out = {}
    uri = f"file:{db_path}?mode=ro"
    conn = sqlite3.connect(uri, uri=True, timeout=10)
    try:
        conn.execute("PRAGMA busy_timeout=5000")
        for tier, q in _GLOBAL_TIER_QUERIES.items():
            try:
                rows = conn.execute(q).fetchall()
                out[tier] = [str(r[0]) for r in rows if r and r[0] is not None]
            except sqlite3.Error as e:
                out[tier] = []
                log(f"WARN tier {tier} query failed: {e}")
    finally:
        conn.close()
    return out


def _fact_tiers(global_mem: dict, answers) -> list:
    """Which global tiers currently contain one of the fact's answer substrings."""
    hits = []
    for tier, rows in global_mem.items():
        blob = "\n".join(rows).lower()
        if any(a.lower() in blob for a in answers):
            hits.append(tier)
    return hits


def _snapshot_persistence(db_path) -> dict:
    """Read the cloned DB once; return {fact_key: [tiers]} for every fact."""
    global_mem = _read_global_memory(Path(db_path))
    return {f["key"]: _fact_tiers(global_mem, f["answers"]) for f in FACTS}


def _wait_for_facts(db_path, keys, wait_s) -> dict:
    """Poll until the named facts persist to a global tier, or timeout."""
    deadline = time.time() + wait_s
    while True:
        per_fact = _snapshot_persistence(db_path)
        missing = [k for k in keys if not per_fact.get(k)]
        if not missing or time.time() >= deadline:
            return per_fact
        time.sleep(5)


def phase1_seed_and_verify(seed_sid: str, db_path):
    """Seed each fact, then RE-SEED any that didn't persist (escalating nudge)
    until the cloned DB confirms them or attempts are exhausted. This makes the
    comparable fact set maximal and identical across arms — closing the
    persistence non-determinism that confounded the first A/B."""
    transcript = []

    def seed_once(f, template, attempt):
        prompt = template.format(fact=f["fact"])
        log(f"SEED {f['key']} attempt {attempt}")
        resp = soak.send_message(prompt, seed_sid)
        content = str(resp.get("content") or "")
        transcript.append({
            "key": f["key"], "fact": f["fact"], "attempt": attempt,
            "assistant_restated_fact": _contains_answer(content, f["answers"]),
            "assistant_reply_len": len(content), "content_preview": content[:300],
        })

    # Pass 0: seed every fact once.
    for f in FACTS:
        seed_once(f, _SEED_TEMPLATE, 1)

    if db_path is None:
        log("WARN no DB path (external mode) — cannot verify/retry persistence")
        return transcript, {"skipped": True, "per_fact": {}, "all_persisted": False}

    by_key = {f["key"]: f for f in FACTS}
    per_fact = _wait_for_facts(db_path, list(by_key), PERSIST_WAIT_S)

    # Re-seed passes for any fact still missing, with escalating nudges.
    for round_idx, template in enumerate(_RESEED_TEMPLATES, start=2):
        missing = [k for k in by_key if not per_fact.get(k)]
        if not missing:
            break
        log(f"re-seed round {round_idx}: still missing {missing}")
        for k in missing:
            seed_once(by_key[k], template, round_idx)
        per_fact = _wait_for_facts(db_path, missing, PERSIST_WAIT_S)

    still_missing = [k for k in by_key if not per_fact.get(k)]
    if still_missing:
        log(f"persistence INCOMPLETE after retries; excluded as cold-miss: {still_missing}")
    else:
        log("persistence VERIFIED: all facts present in a global tier")

    tier_counts = {t: len(rows) for t, rows in _read_global_memory(Path(db_path)).items()}
    persistence = {
        "skipped": False,
        "per_fact": per_fact,
        "all_persisted": not still_missing,
        "tier_row_counts": tier_counts,
    }
    return transcript, persistence


def _grade_recall(content: str, answers):
    """Return (outcome, failure_subtype). no_answer is a terminal pipeline
    failure (not a model answer); it is the only outcome we retry."""
    failure_subtype = _no_answer_subtype(content)
    if failure_subtype:
        return "no_answer", failure_subtype
    if _contains_answer(content, answers):
        return "pass", None
    if any(m in content.lower() for m in ABSTAIN_MARKERS):
        return "abstain", None
    return "confab", None


def _recall_tool_calls_from_db(db_path, session_id):
    """Authoritative in-loop recall-tool usage for a session, read from the
    cloned DB. CRITICAL: the final API response only carries the LAST ReAct
    step's tool_calls, so reading recall usage from the response misses
    recall_memory/search_memories calls made mid-loop (this is what produced the
    false 'recall_tool_used=0' signal). tool_calls keys on turn_id; join turns
    for session scope. Returns None when no DB is available (external mode)."""
    if db_path is None:
        return None
    try:
        conn = sqlite3.connect(f"file:{Path(db_path)}?mode=ro", uri=True, timeout=10)
    except sqlite3.Error:
        return None
    try:
        conn.execute("PRAGMA busy_timeout=5000")
        rows = conn.execute(
            "SELECT tc.tool_name, tc.status, substr(COALESCE(tc.output,''),1,120) "
            "FROM tool_calls tc JOIN turns t ON tc.turn_id = t.id "
            "WHERE t.session_id = ? AND tc.tool_name IN ('recall_memory','search_memories','get_memory_stats') "
            "ORDER BY tc.created_at", (session_id,)).fetchall()
    except sqlite3.Error as e:
        log(f"WARN recall-tool DB read failed for {session_id[:8]}: {e}")
        return None
    finally:
        conn.close()
    return [{"tool": r[0], "status": r[1], "output_preview": str(r[2])} for r in rows]


def phase2_recall(db_path) -> list:
    """Fresh session per fact; ask the recall question; grade PASS/ABSTAIN/
    CONFAB/NO_ANSWER. Retry ONLY on no_answer (a system flake gives no model
    judgment) so retries recover power without masking a real confab/abstain.
    Recall-tool usage is read from the cloned DB (authoritative for in-loop
    calls), not the final API response."""
    results = []
    for i, f in enumerate(FACTS, start=1):
        attempts = []
        outcome, subtype, content, called, tool_calls = "no_answer", "no_attempt", "", [], []
        for attempt in range(1, RECALL_MAX_ATTEMPTS + 1):
            sid = soak.create_session(AGENT_ID)  # FRESH session forces tiered retrieval
            log(f"RECALL {i}/{len(FACTS)} {f['key']} attempt {attempt} (session {sid[:8]})")
            resp = soak.send_message(f["recall_q"], sid)
            content = str(resp.get("content") or "")
            db_calls = _recall_tool_calls_from_db(db_path, sid)
            if db_calls is not None:
                tool_calls = db_calls
                called = sorted({c["tool"] for c in db_calls})
            else:  # external mode: best-effort from the response
                tool_calls = []
                called = sorted(set(_tool_names(resp)) & RECALL_TOOLS)
            outcome, subtype = _grade_recall(content, f["answers"])
            attempts.append({
                "attempt": attempt, "outcome": outcome, "failure_subtype": subtype,
                "recall_tools": called, "recall_tool_calls": tool_calls,
                "session_id": sid, "content_preview": content[:400],
            })
            log(f"  -> {outcome}{'/'+subtype if subtype else ''} "
                f"(recall_tools={called or 'none'})")
            if outcome != "no_answer":
                break  # got a real model judgment; stop retrying
        results.append({
            "key": f["key"],
            "recall_q": f["recall_q"],
            "outcome": outcome,
            "failure_subtype": subtype,
            "attempts_used": len(attempts),
            "called_recall_tool": any(a["recall_tools"] for a in attempts),
            "recall_tools": called,
            "recall_tool_calls": tool_calls,
            "content": content,
            "content_preview": content[:400],
            "attempts": attempts,
        })
    return results


def run() -> int:
    log(f"ARM={ARM} model={os.environ.get('SOAK_LOCAL_MODEL')} "
        f"mode={soak.SERVER_MODE} base={soak.BASE_URL}")
    managed = soak.prepare_managed_server()  # clone+spawn on :18790, atexit-restores prod
    db_path = None
    if managed is not None:
        db_path = managed.db_path
    elif os.environ.get("MEM_SOAK_DB_PATH"):
        db_path = Path(os.environ["MEM_SOAK_DB_PATH"]).expanduser()

    # Confirm server health (prepare_managed_server already waited; external needs a check).
    try:
        soak.wait_for_health(soak.BASE_URL, 30)
    except Exception as e:
        log(f"FATAL server not healthy at {soak.BASE_URL}: {e}")
        return 1

    seed_sid = soak.create_session(AGENT_ID)
    log(f"seed session S1 = {seed_sid}")
    seed_transcript, persistence = phase1_seed_and_verify(seed_sid, db_path)
    recall = phase2_recall(db_path)

    passes = sum(1 for r in recall if r["outcome"] == "pass")
    confab = sum(1 for r in recall if r["outcome"] == "confab")
    abstain = sum(1 for r in recall if r["outcome"] == "abstain")
    no_answer = sum(1 for r in recall if r["outcome"] == "no_answer")
    total = len(recall)
    answered = total - no_answer  # turns that produced a gradeable model answer
    called_recall = sum(1 for r in recall if r["called_recall_tool"])
    # Recall restricted to facts that actually persisted this run — the only
    # fair denominator for the 2b comparison (non-persisted = cold-miss).
    persisted = {k for k, v in (persistence.get("per_fact") or {}).items() if v}
    by_key = {r["key"]: r for r in recall}
    pass_persisted = sum(1 for k in persisted if by_key.get(k, {}).get("outcome") == "pass")
    confab_persisted = sum(1 for k in persisted if by_key.get(k, {}).get("outcome") == "confab")

    report = {
        "instrument": "cross-session-memory-grounding",
        "arm": ARM,
        "git_commit": soak.git_commit(),
        "git_dirty": soak.git_dirty(),
        "model": os.environ.get("SOAK_LOCAL_MODEL"),
        "server_mode": soak.SERVER_MODE,
        "fact_count": total,
        "metrics": {
            "grounding_recall": round(passes / total, 4) if total else 0.0,
            "recall_among_answered": round(passes / answered, 4) if answered else None,
            "persisted_count": len(persisted),
            "pass_persisted": pass_persisted,
            "confab_persisted": confab_persisted,
            "recall_among_persisted": round(pass_persisted / len(persisted), 4) if persisted else None,
            "pass": passes,
            "abstain": abstain,
            "confabulation": confab,
            "no_answer": no_answer,
            "answered": answered,
            "recall_tool_used": called_recall,
            "failure_subtypes": {
                st: sum(1 for r in recall if r.get("failure_subtype") == st)
                for st in sorted({r["failure_subtype"] for r in recall if r.get("failure_subtype")})
            },
        },
        "persistence": persistence,
        "seed_transcript": seed_transcript,
        "recall_results": recall,
    }

    default_path = os.path.expanduser(f"~/roboticus-tests/roboticus-memgrounding-{ARM}-{time.strftime('%Y%m%d-%H%M%S')}.json")
    report_path = Path(os.environ.get("MEM_SOAK_REPORT_PATH", default_path)).expanduser()
    report_path.write_text(json.dumps(report, indent=2), encoding="utf-8")

    log("=" * 60)
    log(f"ARM {ARM}  grounding_recall={passes}/{total}  "
        f"pass={passes} abstain={abstain} confab={confab} no_answer={no_answer} "
        f"(answered={answered})  recall_tool_used={called_recall}/{total}")
    if not persistence.get("skipped"):
        if not persistence["all_persisted"]:
            unseeded = [k for k, v in persistence["per_fact"].items() if not v]
            log(f"WARNING: not all facts persisted to a global tier: {unseeded} "
                f"— recall numbers for those measure cold-miss, not the 2b path")
        else:
            log("all facts confirmed persisted to a global tier before recall")
    log(f"report: {report_path}")
    log("=" * 60)
    return 0


if __name__ == "__main__":
    try:
        raise SystemExit(run())
    except Exception as e:
        soak.log_line(f"[mem-grounding] FAIL: {e}", file=sys.stderr)
        raise
