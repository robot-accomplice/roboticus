# Browser And Carbonyl

Roboticus treats browser access as a runtime browser capability, not as a
plugin family and not as a replacement for web search.

## What Browser Access Is For

Use browser access when Roboticus needs rendered-page evidence, page text, or a
runtime-backed browser action. Use web search when Roboticus needs public-web
discovery and a search API or operator-owned search gateway is configured.

These are different capabilities:

- Web search finds candidate sources through a configured API/gateway.
- Browser access opens or reads rendered pages.
- Carbonyl is one possible browser backend.

Roboticus must not use Google, DuckDuckGo, or similar consumer search-result
pages through browser automation or HTML scraping as its canonical search path.
Those providers require API-backed access or no search-provider tool is
advertised.

For setup, configure `[web_tools].web_search_url` with a JSON search API or
operator-owned gateway and set `[web_tools].web_search_api_key` if that gateway
requires a bearer token. Browser access, including Carbonyl, should not be used
as a workaround for missing search credentials.

## Backend Ownership

The browser backend is selected by runtime configuration. Native CDP remains the
baseline backend. Carbonyl is an external executable backend that sits behind
the same runtime browser facade.

That means:

- Browser policy stays centralized.
- Browser action names stay stable across backends.
- Backend choice is visible in status and diagnostics.
- Unsupported Carbonyl actions fail visibly instead of silently falling back to
  native CDP.

Carbonyl is not installed or invoked as a Roboticus plugin. If it is enabled,
it is a core browser backend selected through configuration.

## Current Carbonyl Scope

The Carbonyl executable backend supports rendered-page navigation and read
flows. It is intended for actions such as:

- navigate to a URL
- read rendered page content
- reload the current page

Action families such as click, type, evaluate, or screenshot are not considered
Carbonyl-parity features unless the runtime reports support for them. When a
selected backend cannot perform an action, Roboticus should return a typed
backend failure with the selected backend and the unsupported action.

## Operator Checks

Before relying on Carbonyl:

- Install the Carbonyl executable on the target host.
- Configure the Roboticus browser backend to use Carbonyl.
- Check runtime browser status for selected backend, availability, running
  state, and last failure.
- Run a rendered-page navigation/read proof.

If Carbonyl is selected but unavailable, Roboticus should report the missing
executable or launch failure. It should not quietly use the native browser and
claim the Carbonyl path worked.

## Troubleshooting

If browser access fails:

- Verify whether the request needed web search or rendered-page access.
- Check which backend is selected.
- Check whether the selected executable exists and can run from the same user
  account as the daemon.
- Check whether the requested action is supported by the selected backend.
- Check pipeline traces and browser diagnostics for backend, action, and
  failure reason.
