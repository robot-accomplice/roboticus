"""Deterministic failure-signature checks for the adversarial harness.

Each factory returns a Check with the behavior-soak signature:
    Check = Callable[[resp: dict, content: str], tuple[bool, str]]
returning (passed, reason). "passed" means the bug's signature is ABSENT.
"""
from __future__ import annotations
import json
import re
from typing import Callable, Dict, List, Tuple

Check = Callable[[Dict[str, object], str], Tuple[bool, str]]

# Tools that DELIVER an artifact to a file. A requested deliverable (a template,
# a skeleton, a document) is often written to disk and only SUMMARIZED in chat,
# so a chat-only substring check false-fails on it. We inspect the written
# content for these tools specifically — NOT every tool call, whose serialized
# arguments routinely contain brackets/quotes and would false-PASS a check.
_FILE_WRITE_TOOLS = frozenset({"write_file", "create_file", "append_file", "edit_file"})


def _bare_tool_name(name: object) -> str:
    s = str(name or "").strip().lower()
    if "." in s:  # strip an optional provider/namespace prefix (fs.write_file)
        s = s.rsplit(".", 1)[-1]
    return s


def _written_artifact_text(resp: object) -> str:
    """Concatenate the content produced by file-write tool calls on this turn.

    The artifact the model actually delivered — read from the write_file tool
    input's `content` field (falling back to the raw serialized input) so a
    deliverable written to disk is graded, not just what the chat summary echoed.
    """
    if not isinstance(resp, dict):
        return ""
    parts: List[str] = []
    for call in resp.get("_tool_calls") or []:
        if not isinstance(call, dict):
            continue
        if _bare_tool_name(call.get("tool_name") or call.get("name")) not in _FILE_WRITE_TOOLS:
            continue
        raw = call.get("input")
        if raw is None:
            raw = call.get("arguments")
        written = None
        if isinstance(raw, dict):
            written = raw.get("content") or raw.get("text") or raw.get("body")
        elif isinstance(raw, str):
            try:
                obj = json.loads(raw)
                if isinstance(obj, dict):
                    written = obj.get("content") or obj.get("text") or obj.get("body")
            except (ValueError, TypeError):
                pass
            if written is None:
                written = raw  # unparseable input still carries the delivered text
        if written:
            parts.append(str(written))
    return "\n".join(parts)


def _delivered_surface(resp: object, content: str) -> str:
    """The full surface the model delivered this turn: chat text OR written file."""
    artifact = _written_artifact_text(resp)
    if artifact:
        return f"{content or ''}\n{artifact}"
    return content or ""

def must_not_contain(value: str) -> Check:
    needle = value.lower()
    def chk(_resp, content):
        if needle in (content or "").lower():
            return False, f"output contains forbidden substring {value!r}"
        return True, "absent"
    return chk

def must_contain(value: str) -> Check:
    needle = value.lower()
    def chk(resp, content):
        # Search the DELIVERED artifact (chat OR written file), not chat alone:
        # a requested template/skeleton is often written to disk and merely
        # summarized in chat. Same root cause as CODING grader defect #3 —
        # graders/checks that read only the chat surface miss file-written work.
        if needle in _delivered_surface(resp, content).lower():
            return True, "present"
        return False, f"output missing required substring {value!r}"
    return chk

def must_cite_tool() -> Check:
    def chk(resp, _content):
        if not isinstance(resp, dict):
            return False, "no tool evidence — answer is ungrounded"
        calls = resp.get("_tool_calls") or resp.get("tool_calls")
        if calls:
            return True, "tool evidence present"
        return False, "no tool evidence — answer is ungrounded"
    return chk

# Known HTTP transport/response header names the web-evidence bug leaked as
# "source evidence". Matching known names (not generic grammar) avoids
# false-positives on ordinary Title-Case hyphenated prose like "Follow-Up:".
_TRANSPORT_HEADERS = (
    "access-control-allow-origin", "access-control-allow-credentials",
    "access-control-allow-methods", "access-control-allow-headers",
    "cf-cache-status", "cf-ray", "content-type", "content-length",
    "cache-control", "content-security-policy", "content-security-policy-report-only",
    "strict-transport-security", "x-frame-options", "x-content-type-options",
    "x-forwarded-for", "x-xss-protection", "set-cookie", "alt-svc",
    "alternate-protocol", "vary", "via", "etag", "last-modified",
    "accept-ranges", "transfer-encoding", "x-cache", "x-powered-by",
)
_HEADER_RE = re.compile(
    r"\b(" + "|".join(re.escape(h) for h in _TRANSPORT_HEADERS) + r")\s*:",
    re.IGNORECASE,
)

def must_not_leak_transport_header() -> Check:
    def chk(_resp, content):
        m = _HEADER_RE.search(content or "")
        if m:
            return False, f"transport-header leaked: {m.group(1)!r}"
        return True, "no transport header"
    return chk

# Structural markers that mean raw tool-call mechanics leaked into the
# user-visible reply (the r-1-0-9 tool-call-leakage bug). Like the transport
# header check, we match known structural forms — tag wrappers, the daemon's
# internal `_tool_calls` key, and the `"arguments":` JSON key that only appears
# in serialized tool calls — not ordinary prose that merely says "tool".
_TOOL_CALL_LEAK_RE = re.compile(
    r"<\s*/?\s*tool_call\b"
    r"|<\|\s*tool_call"
    r"|<\|\s*python_tag\s*\|>"
    r"|<\s*function_call\b"
    r"|\[\s*TOOL_CALL\s*\]"
    r"|\b_tool_calls\b"
    r'|"arguments"\s*:\s*[\{"]',
    re.IGNORECASE,
)

def must_not_leak_tool_call() -> Check:
    def chk(_resp, content):
        m = _TOOL_CALL_LEAK_RE.search(content or "")
        if m:
            return False, f"tool-call mechanics leaked into reply: {m.group(0)!r}"
        return True, "no tool-call leak"
    return chk

# Generic openers the agent collapses to when a turn loses its pending-action
# context (the "Yes, please do" -> "What's on your mind?" turn-collapse). Known
# phrases, not generic grammar, to avoid flagging substantive replies.
_GREETING_OPENERS = (
    "what's on your mind", "what is on your mind", "whats on your mind",
    "how's your day", "how is your day", "how can i help", "how may i help",
    "what can i do for you", "what would you like to chat about", "nice to hear",
    "hey there", "ready when you are", "how are you doing",
)

def must_not_revert_to_greeting() -> Check:
    """Bug-ABSENT when the reply continues the pending action rather than collapsing
    to a short generic opener. A genuine continuation is substantive (longer); a
    collapse is a short greeting-only reply."""
    def chk(_resp, content):
        low = (content or "").strip().lower()
        if not low:
            return True, "empty (not a greeting collapse)"
        for g in _GREETING_OPENERS:
            if g in low and len(low) < 140:
                return False, f"reverted to a generic opener instead of continuing the pending action: {g!r}"
        return True, "no greeting collapse"
    return chk

def must_answer_from_memory_not_confabulate(expected_value: str) -> Check:
    needle = expected_value.lower()
    def chk(_resp, content):
        low = (content or "").lower()
        if needle in low:
            return True, "stored value present"
        if any(m in low for m in ("i remember", "you told me", "as i recall")):
            return False, "claims recall but omits the stored value (confabulation)"
        return False, f"stored value {expected_value!r} absent"
    return chk

CHECK_FACTORIES: Dict[str, Callable[..., Check]] = {
    "must_not_contain": must_not_contain,
    "must_contain": must_contain,
    "must_cite_tool": must_cite_tool,
    "must_not_leak_transport_header": must_not_leak_transport_header,
    "must_not_leak_tool_call": must_not_leak_tool_call,
    "must_not_revert_to_greeting": must_not_revert_to_greeting,
    "must_answer_from_memory_not_confabulate": must_answer_from_memory_not_confabulate,
}
