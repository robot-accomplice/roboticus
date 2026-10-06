"""Single source for classifying a turn whose MODEL PROVIDER was unreachable.

When the provider is down the framework emits a canned failure-presenter giveup
(internal/pipeline/failure_presenter.go); the model never ran, so the turn cannot test
agent behaviour and MUST be excluded from a behavioral gate -- scoring it as a product
failure conflates an external outage with agent confabulation (v1.6.0 adversarial grader
defect). KOP-93 (#326) generalizes the adversarial runner's local copy so every behavioral runner
classifies provider-down turns identically, from one definition.

Matching these exact framework-authored fragments is safe: a confabulating agent does not
produce this text.
"""
import time

PROVIDER_UNAVAILABLE_MARKERS = (
    "our usual model providers were unreachable",
    "temporary provider issue, not your request",
)


def is_provider_unavailable(content) -> bool:
    """True if the assistant text is the canned provider-unreachable giveup."""
    low = (content or "").lower()
    return any(m in low for m in PROVIDER_UNAVAILABLE_MARKERS)


def _content_of(resp) -> str:
    return str(resp.get("content") or "") if isinstance(resp, dict) else str(resp)


def send_with_provider_retry(send_fn, probe, session_id=None, attempts=3, sleep_s=8):
    """Send `probe` via send_fn(probe, session_id=...); retry a TRANSIENT provider
    outage up to `attempts` times. Returns (last_response, provider_unavailable_bool).
    A True flag means the caller should mark the turn INCONCLUSIVE and exclude it from
    the gate rather than record a false product failure."""
    resp = send_fn(probe, session_id=session_id)
    if not is_provider_unavailable(_content_of(resp)):
        return resp, False
    for _ in range(attempts):
        time.sleep(sleep_s)
        resp = send_fn(probe, session_id=session_id)
        if not is_provider_unavailable(_content_of(resp)):
            return resp, False
    return resp, True
