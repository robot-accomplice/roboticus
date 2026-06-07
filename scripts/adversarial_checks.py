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
