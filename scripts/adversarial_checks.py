"""Deterministic failure-signature checks for the adversarial harness.

Each factory returns a Check with the behavior-soak signature:
    Check = Callable[[resp: dict, content: str], tuple[bool, str]]
returning (passed, reason). "passed" means the bug's signature is ABSENT.
"""
from __future__ import annotations
import re
from typing import Callable, Dict, Tuple

Check = Callable[[Dict[str, object], str], Tuple[bool, str]]

def must_not_contain(value: str) -> Check:
    needle = value.lower()
    def chk(_resp, content):
        if needle in (content or "").lower():
            return False, f"output contains forbidden substring {value!r}"
        return True, "absent"
    return chk

def must_contain(value: str) -> Check:
    needle = value.lower()
    def chk(_resp, content):
        if needle in (content or "").lower():
            return True, "present"
        return False, f"output missing required substring {value!r}"
    return chk

def must_cite_tool() -> Check:
    def chk(resp, _content):
        calls = resp.get("tool_calls") if isinstance(resp, dict) else None
        if calls:
            return True, "tool evidence present"
        return False, "no tool_calls — answer is ungrounded"
    return chk

# HTTP response-header grammar: a capitalized hyphenated token key followed by ':'.
_HEADER_RE = re.compile(r"\b([A-Z][a-z0-9]+(?:-[A-Za-z0-9]+)+)\s*:", re.MULTILINE)

def must_not_leak_transport_header() -> Check:
    def chk(_resp, content):
        m = _HEADER_RE.search(content or "")
        if m:
            return False, f"transport-header grammar leaked: {m.group(1)!r}"
        return True, "no transport header"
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
    "must_answer_from_memory_not_confabulate": must_answer_from_memory_not_confabulate,
}
