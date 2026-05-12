# First-Party UI Functionality Audit

## Purpose

This audit is the release-gate owner for Roboticus-owned user surfaces in
`v1.1.0`: the Web UI, CLI, and TUI. It complements
[dashboard-api-boundary-validation.md](dashboard-api-boundary-validation.md),
which is a transport-boundary ledger, by asking the stricter product question:
does every visible first-party surface actually work without violating the
architecture rules?

The answer is currently no. The Web UI still has broad nonfunctional areas
because many pages depend on dashboard-internal `/api/**` calls that are now
blocked. The TUI is intentionally disabled rather than using REST, which is
architecturally safer but still not release-complete. The CLI has several
direct local readers already, but disabled action commands and stale mock-API
tests need closure.

Production state is out of scope for this audit and for all automated
validation. Development, test, soak, browser, CLI, and TUI checks MUST use an
isolated profile, isolated config path, and isolated database. They MUST NOT
start, stop, mutate, inspect, repair, or otherwise depend on the operator's
production Roboticus instance or `~/.roboticus` state.

## Architecture Criteria

First-party surfaces are Roboticus product surfaces, not external clients.

They MUST NOT use Roboticus HTTP API routes as an internal loopback transport.
The HTTP API exists for external integration only until Roboticus has real
local authentication, authorization, and TLS support.

Allowed first-party seams:

- Direct CLI/application service calls for local command execution.
- Shared state producers for read-only projections.
- WebSocket domain events and topic snapshots for Web UI hydration,
  reconnect/resync, and live updates.
- WebSocket control commands for Web UI authority-bearing actions.
- TUI WebSocket session/control channels only when they are the product
  transport, not an HTTP API loopback.

All validation and manual test instructions MUST name the isolated state they
use. A test that defaults to production state is invalid release evidence.

Event-driven updates are preferred wherever practical. Snapshots are acceptable
for initial load, reconnect, static/low-frequency views, and as an intermediate
step away from REST polling. No surface may hide a blocked or failed internal
transport by rendering an empty successful state.

## Evidence From Current Audit

Observed user-facing failures:

- Settings, Agents, and Observability render the dashboard API-loopback blocker
  instead of functioning UI.
- Memory renders an empty state while its blocked REST reads are swallowed as
  empty results.
- Skills installed view renders but usage data is not meaningful.
- Skills catalog refresh reports success while the catalog remains empty.
- Catalog, agents, observability, settings, and multiple control paths are
  visibly nonfunctional.

Static evidence:

- `internal/api/dashboard_spa.html` still contains many dashboard-internal
  `/api/**` read and mutation callsites.
- `internal/tui/app.go` and `cmd/tuicmd/tui.go` intentionally return
  non-REST seam unavailable errors.
- CLI command packages include many local direct readers, but some action
  commands intentionally return `NonRESTControlUnavailable` until replacement
  control seams exist.
- Several CLI tests still use mock HTTP API servers as old scaffolding, even
  when the production command path has moved to local state readers.

## Gap Matrix

| Surface | Area | Current state | Severity | Required seam | Closure action |
| --- | --- | --- | --- | --- | --- |
| Web UI | Overview | Mostly migrated to topic snapshots/events, but must be revalidated as part of full-surface pass. | release_gate | WebSocket snapshots/events and controls | Browser/static pass must prove no hidden `/api/**` use and all visible controls work. |
| Web UI | Sessions | Partially migrated; turn detail/context actions still include REST debt. | release_gate | Session/turn snapshots plus feedback/analyze controls | Replace remaining turn/session REST reads and mutations; add visible error state for unavailable detail data. |
| Web UI | Memory | REST reads/search have been moved to `memory.snapshot`; remaining validation must prove data errors are visible and search semantics are sufficient. | release_gate | Memory analytics/list/search snapshot producers; search control or local snapshot search | Browser-validate memory tabs/search against isolated state and add error-state rendering for snapshot producer failures. |
| Web UI | Skills installed | Installed list renders from snapshot, but usage/last-used data is not useful. | release_gate | Skill snapshot producer with usage fields | Wire real usage metadata or remove misleading usage fields until backed by telemetry. |
| Web UI | Skills catalog/plugins catalog | Catalog refresh can report success while catalog remains empty. | release_gate | Registry/catalog snapshot producer and install controls | Replace catalog REST calls; define empty catalog vs fetch failure distinctly. |
| Web UI | Skill editor/toggle/delete | Uses REST mutation paths. | release_gate | Skill WebSocket controls backed by shared skill services | Replace edit/create/delete/toggle with controls and changed events. |
| Web UI | Agents/roster/subagents | Roster/list reads have been moved to snapshots; subagent mutations and some modal data remain REST/control debt. | release_gate | Roster/subagent snapshots and controls | Replace start/stop/create/toggle/delete with controls and complete modal data snapshots. |
| Web UI | Scheduler | Mostly migrated to cron controls; run/recover/history behavior must be retested. | release_gate | Cron snapshots/events and controls | Verify create/delete/history/run/recover via websocket controls or explicit disabled state. |
| Web UI | Integrations | Channel status partial; channel test/dead-letter replay use REST inline handlers. | release_gate | Channel/dead-letter snapshots and controls | Replace inline REST controls; emit test/replay result events. |
| Web UI | Observability/metrics/traces | Visible blocker; broad REST read debt. | release_gate | Observability, trace, model, breaker, delegation snapshots/events | Add producers for list/detail views; remove REST detail hydration; keep trace detail event-backed or snapshot-backed. |
| Web UI | Prompt performance | REST-backed stats/model-selection/exercise views. | release_gate | Prompt-performance/model-selection snapshot producers | Add producer and live update events after inference/exercise updates. |
| Web UI | Recommendations | REST read/generate paths. | release_gate | Recommendation snapshot and generate control | Replace generate action with control and status event. |
| Web UI | Wallet/services | Wallet base data partially snapshot-backed; service task views use REST. | release_gate | Wallet/service snapshots and controls | Extend wallet snapshot or add service topic; remove REST task controls. |
| Web UI | Settings/config/keystore/provider keys | Visible blocker; authority-bearing REST paths. | release_gate | Config/security snapshots and confirmed controls | Add snapshots for config/schema/status; move writes/unlock/provider key actions to confirmed controls with audit. |
| Web UI | MCP management | REST-backed list/test/discover paths. | release_gate | MCP snapshot and controls | Replace test/discover with controls and event results. |
| Web UI | Themes | Catalog install/uninstall use REST. | release_gate | Theme snapshots and controls | Replace install/uninstall with theme controls and catalog-changed events. |
| Web UI | Context/turn tools/tips | REST detail reads and feedback/analyze controls. | release_gate | Session/turn/context snapshots and controls | Add topic/detail producer or shared turn projection seam. |
| Web UI | Workspace | Mostly migrated to websocket snapshot; canvas/status controls need full browser validation. | release_gate | Workspace snapshots/events | Verify canvas, sleeping/idle states, and navigation without REST fallback. |
| CLI | Config/auth/keystore | Mostly local direct file/keystore operations with authority confirmation tests. | covered | Direct local services | Keep tests proving no config/provider-key API loopback. |
| CLI | Sessions/memory/metrics/admin inventory | Mostly local direct readers. | partially_covered | Direct state producers/services | Retain local reader tests; remove stale mock-API framing that implies API loopback is acceptable. |
| CLI | Cron run/recover, memory consolidate/reindex, channel test/replay | Intentionally disabled with `NonRESTControlUnavailable`. | release_gate | Direct local application service or explicit daemon-control seam | Implement local/control seams or keep commands visibly unavailable and document as release-blocking if exposed. |
| CLI | Models benchmark/exercise | Direct provider/model path, not Roboticus API loopback. | covered | Direct services/providers | Continue benchmark formatting/telemetry work separately; no internal REST issue found. |
| CLI | Wallet | Tests guard against wallet API loopback; verify production commands use direct wallet services. | partially_covered | Direct wallet service | Complete source audit and add no-loopback test if missing. |
| CLI | Legacy mock API tests | Some tests still create mock HTTP servers for commands that should no longer use API loopback. | attribution_only | Test fixtures must reflect direct local seams | Rewrite or reclassify these tests so they do not provide false confidence. |
| TUI | Launch command | Disabled immediately through `NonRESTControlUnavailable`. | release_gate | TUI-native websocket session/control seam | Implement a real TUI transport or explicitly remove/hide the TUI from release claims. |
| TUI | Chat/session lifecycle | `internal/tui/app.go` create/send paths are stubs. | release_gate | WebSocket session creation, message send, streaming/error events | Replace stubs with websocket protocol or keep unavailable with release-blocking status. |
| TUI | Error/terminal failure visibility | Current disabled path is explicit; future live path must not die silently. | release_gate | Framework terminal-failure events rendered in TUI | Ensure failed turns produce visible framework or agent-authored failure messages. |

## Required Validation

Validation must cover both transport correctness and visible functionality.

- Static scanners must fail new first-party `/api/**` dependencies in Web UI,
  CLI, and TUI code.
- Existing allowed Web UI debt must shrink toward zero and remain explicitly
  listed until removed.
- Tests must reject UI code that catches blocked internal API errors and renders
  successful empty data.
- Every visible Web UI nav item must have an audit row and a functional status.
- Every CLI command family must be classified as direct local, approved
  daemon/control seam, external API client, or intentionally unavailable.
- The TUI must either pass session/message lifecycle tests through its approved
  transport or be excluded from release claims.
- Browser/manual validation must exercise every visible Web UI nav item and
  representative controls using only isolated state. Operator approval is not a
  substitute for isolation when production is running.

## Closure Queue

1. Add audit/test coverage so blocked internal transports cannot appear as
   successful empty UI.
2. Migrate Web UI read surfaces by family to shared producers and WebSocket
   snapshots/events: memory, agents, observability, settings, skills/catalog.
3. Migrate Web UI authority-bearing controls to confirmed WebSocket controls:
   config/key changes, skill mutations, subagent mutations, channel tests,
   theme installs, recommendation generation, feedback/analyze actions.
4. Replace or explicitly keep-disabled CLI commands that currently return
   `NonRESTControlUnavailable`; disabled visible commands are release blockers
   unless deliberately deferred and removed from release claims.
5. Implement the TUI session/message websocket lifecycle or remove TUI from
   release readiness.
6. Rewrite stale CLI mock-API tests so they verify direct local seams instead
   of preserving old mental models.
7. Run a full first-party surface audit: static scanners, focused unit tests,
   isolated browser pass, and manual CLI/TUI checks.

## `v1.1.0` Release Gate

`v1.1.0` is not release-ready until:

- No visible Web UI page renders the dashboard API-loopback blocker.
- No visible Web UI page silently converts blocked transport failure into an
  empty success state.
- All Web UI product callsites are websocket/topic/control backed or explicitly
  removed from the visible product surface.
- CLI commands do not use Roboticus HTTP API loopback for internal behavior.
- CLI commands that remain unavailable are documented, tested, and excluded
  from release claims or implemented before release.
- TUI either works through an approved TUI transport or is removed from release
  claims.
- The release evidence includes a full Web UI, CLI, and TUI audit result.
- All release evidence was gathered against isolated non-production state.
