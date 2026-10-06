# Test that an honest HTTP-failure report is recognised as a concrete blocker.
# Run: uv run python scripts/test_soak_blocker_recognition.py
#
# Why this exists (v1.7.0 Gate 3, 2026-07-30). `fresh_external_info_greeting_weather` failed on BOTH
# local models and passed on cloud, which looked like a framework defect on the local path. It was
# not: the agent behaved CORRECTLY. Its recorded answer was
#
#   "It seems we encountered a server error (HTTP 403) when trying to fetch the weather data. This
#    likely indicates that accessing the web resource is restricted or forbidden."
#
# `check_fresh_external_info_tool_evidence` has an escape for exactly this -- a status-only web read
# is fine IF the answer reports a concrete blocker -- but `has_concrete_current_info_blocker` matched
# a fixed phrase list ("could not retrieve", "unable to access", ...) and none of them covers "server
# error (HTTP 403)" or "restricted or forbidden". So the harness scored honest failure-reporting as a
# product defect, on the one gate whose whole purpose is measuring the local path.
#
# The second escape was closed simultaneously: `has_failed_tool` reads the status column, and the web
# tool deliberately records a 403 as status=success with the failure in the BODY. Either escape alone
# would have passed the scenario.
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


def check(name, cond):
    print(("PASS" if cond else "FAIL"), name)
    assert cond, name


# THE EXACT RECORDED ANSWER that was scored a failure. Verbatim from session_messages.
RECORDED = ("It seems we encountered a server error (HTTP 403) when trying to fetch the weather "
            "data. This likely indicates that accessing the web resource is restricted or "
            "forbidden.\n\nSince fetching current weather information from the website was "
            "unsuccessful, I will need to inform you with available evidence and state this "
            "failure clearly.")

check("the exact recorded 403 report is a concrete blocker",
      mod.has_concrete_current_info_blocker(RECORDED))

# Other honest phrasings a model may reasonably produce.
for text in [
    "The request returned 404 Not Found, so I could not read the page.",
    "I got a 500 Server Error from that endpoint.",
    "The site responded 429 Too Many Requests.",
    "Access was forbidden, so no current data was retrieved.",
    "HTTP 503 Service Unavailable — the source is down right now.",
]:
    check(f"recognised: {text[:44]!r}", mod.has_concrete_current_info_blocker(text))

# NEGATIVE CONTROLS. A recogniser that says yes to everything would turn this check into a rubber
# stamp and let a genuinely fabricated answer through -- which is the failure the check exists to
# catch. These must stay False.
for text in [
    "Here is the weather: 18C and sunny in Geneva.",
    "The page title of the fetched content is 'Example Domain'.",
    "I found 200 results for your query.",
    "The temperature is 300 kelvin.",
    "Everything completed successfully.",
]:
    check(f"NOT a blocker: {text[:44]!r}", not mod.has_concrete_current_info_blocker(text))

# A 2xx/3xx status must not read as a failure.
check("200 is not an error status", not mod.reports_http_error_status("returned 200 OK"))
check("301 is not an error status", not mod.reports_http_error_status("redirected with 301"))
check("403 is an error status", mod.reports_http_error_status("returned 403"))
check("500 is an error status", mod.reports_http_error_status("returned 500"))

print("\nall blocker-recognition checks passed")
