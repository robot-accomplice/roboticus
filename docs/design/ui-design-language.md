# Roboticus Dashboard UI Design Language

This document records the settled design decisions for the Roboticus web dashboard (`internal/api/dashboard/`). Follow these rules whenever you add or change dashboard pages, controls, or copy.

## 1. Visual Direction and Theming

1. **Enterprise Light default.** Default to a clean, professional Enterprise Light theme (`DefaultThemeID = "light"` in `internal/themestate/catalog.go`). Avoid dark-first defaults, rounded "bubbly" chat layouts, gradients, or decorative AI aesthetics.
2. **Flat architectural structure.** Use flat panes separated by `1px` borders, tight typography, and clear visual hierarchy.
3. **100% theme-token driven.** Never hardcode colors, backgrounds, or border hues in `.ent-*` styles (`internal/api/dashboard/dashboard.css`). Use CSS custom properties (`--bg`, `--surface`, `--surface-3`, `--border`, `--text`, `--muted`, `--accent`, `--on-accent`, `--warning`, `--success`, `--error`, `--radius-sm`, `--font`, `--font-mono`) so reskinning works across every theme without per-component overrides.

## 2. Information Architecture and Navigation

1. **Agent-interaction-forward by default.** The landing view is **Workspace** (`#chat`). Users should be able to delegate tasks, answer approvals, and change agent configuration through natural conversation without learning framework internals.
2. **Two top-level modes: `Workspace | Advanced`.**
   - **Workspace** (`ui-mode-agent`, sidebar subtitle `AGENT WORKSPACE`): primary human-facing surfaces — Workspace (`#chat`), Approvals & Review (`#attention`), Schedules & Tasks (`#work`), Channels (`#connections`), and Help.
   - **Advanced** (`ui-mode-operator`, sidebar subtitle `ADVANCED`): deep inspection and administration views (Overview, Sessions, Context, Memory, Skills & Plugins, Agents, Scheduler, Tasks, Integrations, Observability, Wallet, Models, Settings, Workspace files).
   - Never label the secondary mode "Console" or "Operator Console".
3. **Zero stubbed controls.** Every visible button, toggle, and quick action must execute a real operation end-to-end. Do not ship placeholder controls or links that do nothing.
4. **WebSocket-first data plane.** Dashboard pages use WebSocket subscriptions and control requests (`_wsSubscribe`, `_wsControlRequest`). Do not add new direct `fetch('/api/...')` calls in dashboard JS (enforced by `TestDashboard_RemainingInternalAPICallsAreExplicitlyValidated`).

## 3. Sessions, Labels, and Machine-Scope Isolation

1. **Exclude machine-scope sessions from Workspace.** Automated sessions (`scope` starting with `:`, `cron:`, `agency:`, `subagent:`, `heartbeat:`, or `non_interactive: true`) belong in **Advanced -> Sessions**, not in the Workspace conversation rail. Read the canonical `s.scope || s.scope_key` field from `sessions.snapshot`.
2. **No raw UUIDs or opaque alphanumeric IDs as user-facing labels.** Every session label in Workspace, Advanced -> Sessions, and Command Palette (`⌘K`) uses the single-source `formatSessionLabel(s)` helper:
   - Use `nickname` when it is human-readable (not empty, not `Untitled`, not a hex/UUID string).
   - Otherwise use a single-line excerpt of the normalized first user message (`preview` from `sessions.snapshot`).
   - Otherwise fall back to a plain channel label (`New conversation`, `Telegram conversation`, `Email conversation`, `Scheduled task`, `Proactive review`, `Subagent task`).
   - Show the channel/source (`Workspace`, `Telegram`, `Email`, etc.) and relative time in metadata rows instead of truncated hex IDs.
3. **Right-click context menu for session IDs.** Right-clicking any session label or row (`[data-session-context-id]`) opens `#session-context-menu` with **Copy ID to clipboard** (with tooltip `Copy Session ID to clipboard`). Inline `.copy-id-btn` buttons carry the same `title` and `aria-label`: `Copy Session ID to clipboard`.

## 4. Message Formatting and Protocol Hygiene

1. **Never expose raw internal protocol framing as user speech.** Both Workspace (`pages/chat.js`) and Advanced -> Sessions (`pages/sessions.js`) pass messages through `formatSessionMessageForDisplay(m)`:
   - Strip trailing silent-run directives (`If nothing needs the principal's attention, reply with exactly QUIET_RUN and nothing else.`).
   - Unwrap scheduled-task JSON envelopes (`{"task":"..."}`) into plain prose.
   - Label scheduled-task prompts `SCHEDULED TASK` / `Scheduled task` instead of `YOU` / `user`.
2. **No raw CLI instructions in Workspace.** Replace raw `roboticus ...` commands in user-facing empty states or alerts with in-UI actions or plain-language explanations, keeping technical details inside collapsible `<details class="err-details">` disclosures.

## 5. Chat Composer Controls

1. **Icon-only action buttons with tooltips.** The composer controls (`Attach`, `Camera`, `Mic`, `Send`) render `16×16` SVG icons inside `38×38px` `.composer-icon-btn` buttons with no visible text labels.
2. **Tooltips and accessibility.** Every icon-only button carries matching `title` and `aria-label` attributes (`Attach`, `Camera`, `Mic`, `Send`; toggling to `Stop recording` / `Sending…` during active states without restoring text labels).
3. **Vertical alignment.** All composer buttons and the composer `<textarea>` share a `38px` height and centered flex alignment (`.session-chat-input { align-items: center }`).

## 6. Verification Contract

Before merging any dashboard change:
1. Run `go test ./internal/api/ -run 'TestDashboard'`.
2. If any `App` method changed, regenerate the fingerprint golden file:
   `go test -tags browser ./internal/api/ -run TestBrowser_AppFingerprintUnchanged -update-app-fingerprint`
3. Run headless Chrome E2E verification with zero console errors:
   `go test -tags browser -v -run 'TestBrowser_WorkspaceControlsWorkEndToEnd|TestBrowser_AppFingerprintUnchanged' -count=1 ./internal/api/`
