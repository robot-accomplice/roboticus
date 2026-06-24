"""TDD for the fresh-external-info web-evidence check.

Pins the answer-fidelity fix (v1.3.4): a successful web read whose body is real but
COMPACT (e.g. wttr.in's `format=%C+%t+%w+%h` => "Sunny +25C 8km/h 57%") must count as
value-bearing source evidence, not be misread as "URL/status-only". The prior logic
required a >=40-char line OR a hardcoded keyword, so compact real data flipped the check
red on a CORRECT, grounded answer. Run: `uv run python scripts/test_soak_web_evidence.py`.
"""
import importlib.util
import pathlib

_spec = importlib.util.spec_from_file_location(
    "agent_behavior_soak",
    pathlib.Path(__file__).with_name("run-agent-behavior-soak.py"),
)
soak = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(soak)


def _resp(output: str):
    # web_read_tool_calls reads the normalized internal key "_tool_calls".
    return {"_tool_calls": [{"tool_name": "http_fetch", "status": "success", "output": output}]}


def main() -> int:
    failures = []

    # The exact recorded output that flipped the soak red.
    compact = _resp(
        "Source URL: https://wttr.in/Mayran,Switzerland?format=%C+%t+%w+%h&lang=en\n"
        "HTTP 200 200 OK\n\nSunny +25°C ↙18km/h 57%"
    )
    if not soak.has_value_bearing_web_read_evidence(compact):
        failures.append("compact wttr.in body must be value-bearing source evidence")

    ok, _ = soak.check_fresh_external_info_tool_evidence(
        compact, "It's currently sunny and 25°C in Mayran, Switzerland."
    )
    if not ok:
        failures.append("fresh-external-info check must pass for a grounded compact weather answer")

    # A genuinely status-only read (no body) must STILL be rejected -- no regression.
    status_only = _resp("Source URL: https://example.com\nHTTP 200 200 OK")
    if soak.has_value_bearing_web_read_evidence(status_only):
        failures.append("status-only read (no body) must NOT be value-bearing")

    # ABORT v1.3.4: an HTTP-200 with an ERROR/interstitial body must NOT count as source
    # evidence (else a fabricated fresh-info answer over a failed fetch scores green). The
    # digit+letter rule alone would accept these -- they carry digits next to letters.
    for label, bad in [
        ("404 body", "Source URL: https://wttr.in/Nowhere\nHTTP 200 200 OK\n\nERROR 404: location not found"),
        ("rate-limit json", 'Source URL: https://api.x/weather\nHTTP 200 200 OK\n\n{"error":"rate limited, retry after 60s"}'),
        ("js challenge", "Source URL: https://x.com\nHTTP 200 200 OK\n\nPlease enable JavaScript to continue 1"),
    ]:
        if soak.has_value_bearing_web_read_evidence(_resp(bad)):
            failures.append(f"error/interstitial body must NOT be value-bearing: {label}")

    if failures:
        for f in failures:
            print("FAIL:", f)
        return 1
    print("PASS: compact web body recognized; status-only still rejected")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
