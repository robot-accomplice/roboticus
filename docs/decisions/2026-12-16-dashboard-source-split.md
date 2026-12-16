# How to split the dashboard source

- Status: decided
- Date: 2026-12-16
- Decided by: principal (Jonathan Machen, CTO), 2026-12-15; this record adds the matrix and its evidence
- Related: UI audit Priority 4, `internal/api/dashboard.go` (`dashboardParts`), `docs/decisions/2026-12-16-dashboard-browser-tests.md`

## Question

`internal/api/dashboard/index.html` is one file of 15,487 lines. How must its source be split so
that each page has its own file, without a change in what the browser runs?

## Current state

Measured on `feature/ui-approachability` (a76aca71 and later), 2026-12-16:

- One `<script>` element. Its body is one closure, `(function() { ... })();`, of 998,219
  characters.
- The closure holds 192 top-level function declarations, 43 top-level `var` declarations and the
  `App` object literal (lines 3057 to 10369, 130 methods). `App` methods call 64 of the 192
  functions directly; the event handlers after `App` call most of the rest.
- 17 page render methods (`renderOverview`, `renderModels`, ...).
- The script parses in strict mode (`new Function('"use strict";' + body)` succeeds in Node).
- The server sends `script-src 'self' 'nonce-<random>'`. The page has no inline event attributes.
- `dashboard.go` already assembles the page from parts: `dashboardParts` replaces a marker line in
  `index.html` with the content of another embedded file (today only `dashboard.css`). A missing or
  repeated marker panics at init.
- The repository has no `package.json` and no Node build step. `just local-ci` is Go only.

## Candidates

| ID | Candidate | Summary |
|----|-----------|---------|
| C1 | Keep one file | No change. |
| C2 | Assembled source files | Each page's `App` methods move to `dashboard/pages/<page>.js` as `Object.assign(App, { ... });`. `dashboardParts` puts each file at a marker inside the same closure. The browser gets the same single page. |
| C3 | Native ES modules | Each page becomes a module served at its own URL, loaded with `<script type="module" nonce>`. Shared helpers are exported and imported. |
| C4 | Bundler build step | Source in modules; esbuild (or similar) bundles them into one script at build time. |
| C5 | Separate classic scripts | Each page is a classic `<script src>` file. Shared helpers move to `window` so the files can see them. |

## Criteria and weights

Weights were set before scoring and sum to 100.

| Criterion | Weight | How it is measured |
|-----------|--------|--------------------|
| Proof of no behavior change | 30 | Can a test show that the browser ends up with the same code, or must every reference be rewritten and checked by hand? |
| Fit with the CSP and serving | 20 | Changes to the nonce scheme, routes, caching and number of requests. |
| Toolchain | 20 | New tools in the build and in CI. Fewer is better. |
| Per-page ownership and review | 20 | Does each page get its own file, so a change shows as a diff of that page? |
| Cost to reach the target | 10 | References to rewrite, read from the counts above. |

## Matrix

Scores are 0 to 5. Weighted total = sum of (score x weight) / 5.

| Criterion | Weight | C1 | C2 | C3 | C4 | C5 | Evidence |
|-----------|--------|----|----|----|----|----|----------|
| Proof of no behavior change | 30 | 5 | 5 | 1 | 2 | 1 | C2 moves each method's text unchanged into the same closure, so a browser test can compare `App` after init (the same method names, each with the same function source) before and after a move. C3 and C5 move 192 functions, 43 vars and `App` out of one closure: every cross-file reference changes. C4 rewrites them too; the bundle output is not the current script. |
| Fit with the CSP and serving | 20 | 5 | 5 | 3 | 5 | 3 | C2 and C4 keep one response and one nonce. C3 and C5 add one request per file and need routes and cache headers for each; `'self'` already allows them. |
| Toolchain | 20 | 5 | 5 | 5 | 1 | 5 | No `package.json`, no Node step in `just local-ci`. C4 adds Node, a lockfile and a build step before `go build`. |
| Per-page ownership and review | 20 | 0 | 4 | 5 | 5 | 4 | C1 keeps 15,487 lines in one file. C2 and C5 give a file per page; shared helpers stay in `index.html` (C2) or a shared file (C5). C3 and C4 add explicit imports, which also show each page's dependencies. |
| Cost to reach the target | 10 | 5 | 4 | 1 | 1 | 2 | C2 moves method blocks unchanged. C3 and C4 need about 235 exports and the matching imports. C5 needs the 235 names on `window`. |
| **Total** | 100 | 80 | 94 | 60 | 58 | 58 | |

## Decision

C2: assembled source files. Each page's `App` methods move to `internal/api/dashboard/pages/<page>.js`
as `Object.assign(App, { ... });`, placed by `dashboardParts` markers inside the closure, after the
`App` literal.

## Rationale

C2 is the only candidate that splits the source and still lets a test prove that the browser runs
the same code: after init, `App` has the same methods with the same function source as before the
split. Only the order of the keys and the `Object.assign` wrappers change. It changes no route, no nonce and no build tool. Its cost is that shared helpers stay in
`index.html` and a page file does not list what it uses; a page file can still call any helper in
the closure, as today.

## Rejected candidates

- C1: keeps every page in one 15,487-line file. Two changes to different pages touch the same file.
- C3: the best long-term structure, but every one of about 235 shared names changes at once, with no
  byte-level proof, plus one request per module.
- C4: adds a Node toolchain to a Go-only build for a result the Go assembler already gives.
- C5: puts about 235 names on `window` and adds one request per file.

## Consequences

1. Move one page per commit. Before the first move, record a fingerprint of `App` after init (each
   method name with a hash of its function source), read in a real browser by the harness of
   `2026-12-16-dashboard-browser-tests.md`. Each move must leave the fingerprint unchanged; the
   dashboard Go tests must also pass.
2. `dashboardParts` grows one entry per page file. A missing or repeated marker still panics at
   init.
3. Tests that read `dashboardSource` keep working, because they read the assembled page.
4. Revisit C3 when the shared helpers are small enough to export by hand, or if the page ever needs
   to load parts on demand.
