# Browser test harness for the dashboard

- Status: decided
- Date: 2026-12-16
- Decided by: principal (Jonathan Machen, CTO), 2026-12-15: Go-native, picked by a recorded bake-off; this record is the bake-off
- Related: UI audit Priority 4, `docs/decisions/2026-12-16-dashboard-source-split.md`

## Question

Which tool must drive a real browser in the dashboard tests? The tests must see what the Go string
tests cannot: CSP violations and other console errors at run time, layout at a desktop and a phone
viewport, and the live page after the websocket snapshots arrive.

## Current state

- The dashboard tests are Go tests that read the assembled page as a string
  (`dashboardSource`). They cannot run the page.
- `just local-ci` is Go only. The repository has no `package.json`.
- Google Chrome is installed on the development host. CI runners need a Chrome or Chromium binary
  for any candidate except H5.

## Candidates

| ID | Candidate | Summary |
|----|-----------|---------|
| H1 | chromedp | Go module that drives Chrome over the DevTools protocol through a pipe. |
| H2 | rod | Go module that drives Chrome over the DevTools protocol; can download a browser. |
| H3 | playwright-go | Go API over the Playwright Node driver. |
| H4 | Playwright (Node) | The audit's suggestion: tests in TypeScript or JavaScript. |
| H5 | No browser tests | Keep only the Go string tests. |

## Criteria and weights

Weights were set before scoring and sum to 100.

| Criterion | Weight | How it is measured |
|-----------|--------|--------------------|
| Go-native | 25 | No Node runtime in the build or in CI. |
| Sees the required failures | 25 | A probe loads the live dashboard at 390x844, waits for `#content`, reads horizontal overflow, then adds an inline script without the nonce. The harness must report the CSP violation. |
| Maintenance | 20 | Date of the latest release in the Go module proxy. |
| Footprint | 15 | Modules added (`go list -m all`) and probe binary size; downloads it needs. |
| Run time | 15 | Wall time of the probe, launch to result, two runs. |

## Probe

The same probe for H1 and H2, run against a test instance on port 18511 built from
`feature/ui-approachability`, using the installed Chrome in headless mode. Source is in the session
scratchpad; the checks it makes are the ones listed under criterion 2.

| | H1 chromedp v0.24.8 | H2 rod v0.116.2 |
|---|---|---|
| CSP violation reported | yes: "Executing inline script violates the following Content Security Policy directive" | yes, same text |
| Console errors before the provoked one | 0 | 0 |
| Overflow at 390x844 read | yes (false) | yes (false) |
| Run time | 3.96 s, 2.62 s | 2.68 s, 2.43 s |
| Modules (`go list -m all`) | 4 | 9 |
| Probe binary | 5.5 MB | 15.8 MB |
| Latest release | 2026-12-08 | 2024-07-12 |

H3 and H4 were not run. The playwright-go README states that it needs the Playwright driver, a
Node.js runtime of about 50 MB, plus downloaded browsers, installed with
`go run .../cmd/playwright install --with-deps`, and that each minor version needs a matching driver.

## Matrix

Scores are 0 to 5. Weighted total = sum of (score x weight) / 5. A criterion with no evidence is
"n/m" (not measured), and a candidate with an n/m score cannot win.

| Criterion | Weight | H1 | H2 | H3 | H4 | H5 | Evidence |
|-----------|--------|----|----|----|----|----|----------|
| Go-native | 25 | 5 | 5 | 2 | 0 | 5 | H3 needs the Node driver (README); H4 is Node. |
| Sees the required failures | 25 | 5 | 5 | n/m | n/m | 0 | Probe table. H5 runs no page. |
| Maintenance | 20 | 5 | 1 | n/m | n/m | 5 | Proxy release dates. H5 has nothing to maintain. |
| Footprint | 15 | 5 | 3 | 1 | 1 | 5 | 4 vs 9 modules, 5.5 vs 15.8 MB; H3 and H4 download a driver and browsers. |
| Run time | 15 | 4 | 5 | n/m | n/m | 5 | Probe table. |
| **Total** | 100 | 97 | 78 | n/m | n/m | 75 | |

## Decision

H1: chromedp.

## Rationale

chromedp and rod both saw every required failure. chromedp is maintained (release eight days
before this record), adds four modules and has the smaller binary. rod was slightly faster, but its
last release is from July 2024.

## Rejected candidates

- H2 rod: no release since 2024-07-12; more than twice the modules and the binary size.
- H3 playwright-go: needs a Node runtime and a pinned driver per version; not run, so it cannot win.
- H4 Playwright (Node): adds Node and a JavaScript test tree to a Go-only build; not run.
- H5 no browser tests: cannot see a CSP violation, a console error or a layout overflow, which are
  the failures the audit found.

## Consequences

1. Browser tests live behind a build tag (`browser`) so `go test ./...` does not need Chrome. A
   `just` recipe runs them, and `just local-ci` runs it when a Chrome binary is found; it says so
   when it skips.
2. The first tests: zero console errors on every page at 1440x900 and 390x844, no horizontal
   overflow, the Overview hydrates from the websocket, and the `App` fingerprint for the source
   split.
3. chromedp v0.24 has a new generic API (`Do`, `Run[T]`, `Console`). Read `docs/API.md` in the module
   before writing tests; older examples do not compile.
4. Revisit if chromedp stops releasing, or if Firefox or WebKit coverage becomes a requirement.
