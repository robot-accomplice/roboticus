# Roboticus CLI Design Language

## Purpose

Roboticus CLI output is a user interface, not incidental logging. Interactive
commands must be consistent, coherent, appealing, navigable, and intuitive
without weakening scriptability or machine-readable output.

This document defines the design language for human-facing CLI output. It uses
[Command Line Interface Guidelines](https://clig.dev/) as the minimum bar and
incorporates practical CLI-design guidance from
[14 great tips to make amazing CLI applications](https://dev.to/wesen/14-great-tips-to-make-amazing-cli-applications-3gp3).
The repository for
[Building Modern CLI Applications in Go](https://github.com/PacktPublishing/Building-Modern-CLI-Applications-in-Go)
is a non-normative reference for Go-native CLI structure, Cobra/Viper usage,
platform-aware builds, error/timeout handling, and empathetic bug-report paths.
[awesome-cli-apps](https://github.com/agarrharr/awesome-cli-apps) is a
non-normative pattern library for studying real command grammars, table
surfaces, interactivity, terminal dashboards, developer tooling, and data
manipulation workflows.
[The Art of Building Delightful CLIs](https://blog.atlan.com/engineering/the-art-of-building-delightful-clis-lessons-learned-from-building-the-atlan-cli/)
is a non-normative reference for human-first command grammar, categorized help,
guessable commands, uniform syntax, smart defaults, and command evolution.

## Principles

- Human-first interactive output: default terminal output should help an
  operator understand current state, risk, progress, and next action.
- Machine-readable output remains explicit: `--json` and other structured modes
  must not inherit decorative human formatting.
- Say just enough: success output should be useful but brief; diagnostics should
  be available without drowning normal operation in implementation detail.
- Pretty is functional: visual hierarchy, spacing, color, symbols, and tables
  are used only when they improve scanning, grouping, or decision-making.
- Pipe safety matters: animations, color, wrapping, and rich layout must be
  TTY-aware and degrade cleanly for logs, CI, pipes, and `NO_COLOR`.
- One grammar: commands, nouns, verbs, flags, headings, and field labels should
  use consistent words across the CLI, dashboard, docs, and release evidence.
- Guessability is a design target: a user should often be able to infer the
  command from the operation they want to perform.
- Roboticus should feel like Roboticus: the CLI may use a restrained robot /
  runtime / control-room theme, but it must never become noisy, childish, or
  less scriptable.

## Visual Grammar

Interactive output uses a small set of repeatable shapes.

### Section Headers

Use a section header when the command shifts context, for example preflight,
plan, execution, result, repair, or next steps.

Preferred shape:

```text
  ▌ Exercise plan
```

Rules:

- Header text is title case only when it is a proper UI label; otherwise use
  concise sentence-style labels.
- A section header or category label must not be indented farther than the
  content it introduces.
- Leave a blank line after a section header or category label before dense
  tables, scorecards, or multi-row field blocks.
- Use one symbol per section family at most. Do not stack banners, emoji, and
  box art together.
- Do not use symbols in `--json`, `--plain`, redirected, or non-TTY output when
  that output is intended for tools.

### Field Blocks

Use aligned field blocks for small sets of facts.

```text
    Models         1
    Calls          35 prompt rows × 1 iteration = 35 scored calls
    Timeouts       C0/C1 base; C2 1.5×; C3 2×; C4 2.5×
```

Rules:

- Labels are stable vocabulary and should be short.
- Values should be plain language, not raw internal enum names.
- If a value is long enough to wrap, either shorten it or use a table/detail
  section. Do not allow a field block to become prose with aligned labels.

### Tables

Use tables for repeated rows where column comparison matters.

```text
    MODEL                                     ROUTE   ROWS  BASE TIMEOUT
    ────────────────────────────────────────────────────────────────────
    ollama/phi4-mini:latest                   local     35  5m0s
```

Rules:

- Tables need headers.
- Columns should be stable across runs so operators can build visual memory.
- Right-align numeric columns and duration columns when practical.
- Grade columns are fixed-width. Letter grades without a suffix reserve the
  suffix slot (`B `, `A `) so they align with minus grades (`B-`, `A-`).
- Evidence fractions such as `7/7`, percentages, and average duration values
  are right-aligned under their headers.
- Long text belongs in a wrapped detail column only when that column has a clear
  start and continuation indent.
- Human tables may wrap for readability. Machine-readable callers use `--json`,
  CSV/TSV, or future explicit plain/table modes.

### Progress Rows

Progress rows show current unit, status, concise reason, score, timing, and a
bounded preview.

Rules:

- Long-running row streams need headers when fixed-width columns are present.
  Blank ordinary-pass detail cells are acceptable only when the header makes the
  column's purpose obvious.
- `PASS` / `FAIL` carries the primary binary state.
- Ordinary clean passes omit redundant reason text.
- Reason labels are short operator labels, for example `slow`, `llm timeout`,
  and `quality fail`.
- Latency should use value columns rather than prose when lateral space matters.
  Prefer separate `LLM`, `ROBOTICUS`, and `TOTAL` columns over phrases like
  `10.8s llm, 0.1s roboticus (10.9s total)` in dense progress tables.
- Long previews wrap under the preview column, not under the row prefix.
- Row suffixes and annotations are part of the preview/detail field. They must
  be measured and wrapped with that field, never appended after wrapping.
- Warm-up and provider-health errors should be summarized in operator language.
  Do not render raw JSON provider envelopes in human CLI output.
- If both local warm-up calls fail, or two consecutive scored rows fail with
  local-provider reachability/runner failures, stop exercising that model and
  print `model unreachable`. Subsequent models from the same local provider are
  skipped with a note telling the operator to investigate the local model
  framework before continuing.
- Model-emitted chat role tokens such as `<|assistant|>` should be rendered as
  styled role labels like `assistant:` in human output. Raw role tokens are
  diagnostic syntax, not operator-facing prose.
- Spinners and animations are TTY-only.

### Color And Symbols

Color and symbols are affordances, not content.

Rules:

- Never rely on color alone to convey status.
- Respect `--color`, `NO_COLOR`, and non-TTY output.
- Use a small semantic palette:
  - accent color for Roboticus section identity and selected highlights
  - muted color for labels, separators, and secondary metadata
  - severity colors for pass/fail/warning/error state
  - grade-spectrum colors for qualitative score bands
- Color may improve visual hierarchy and brand coherence, not only good/bad
  distinctions, but the text must remain understandable without it.
- Grade-spectrum color is a gradient, not a three-color severity bucket. `F`
  anchors red, `D` moves through orange, `C` through yellow/amber, `B` through
  yellow-green, and `A` anchors green. Minus grades should sit visually below
  their parent grade band.
- Avoid visual noise. If every line is decorated, no line is emphasized.

## Roboticus Theme

The visual theme is "competent robot control room": precise, calm, mechanical,
and useful under pressure.

Allowed theme elements:

- Section marks and accent color that feel like instrumentation, for example
  `▌`.
- Vocabulary such as runtime, route, signal, trace, gate, repair, model, agent,
  and operator when those words are accurate.
- Compact status labels that feel like instrumentation: `ready`, `blocked`,
  `repair`, `slow`, `llm timeout`, `quality failure`.
- Optional banners for major interactive dashboards or long-running workflows,
  provided they are TTY-only and suppressible.

Avoid:

- Robot emoji as a general-purpose prefix.
- Decorative ASCII art in routine command output.
- Cute phrasing for errors or safety warnings.
- Theme words that obscure actual system state.

If the theme conflicts with clarity, clarity wins.

## Command Grammar

- Prefer resource nouns with predictable verbs: `models exercise`,
  `agency status`, `mechanic repair`, `daemon start`.
- Prefer the shape `roboticus [resource] [action] [target] [flags]` unless a
  specific workflow is clearer with `roboticus [action] [resource]`.
- Use established flag names where they exist, for example `--file`, `--output`,
  `--json`, `--quiet`, `--yes`, `--dry-run`, and `--force`.
- Avoid surprising verbs or hidden mutations behind read-like commands.
- If a command has `get`, it should usually have a symmetric `set` or an
  explicitly documented reason why not.
- Examples are part of the interface. Complex commands should have examples in
  help text or linked docs.
- Common workflow commands should suggest the next useful command when it is
  materially helpful.
- New command families should be categorized in help output so discovery does
  not degrade as the CLI grows.
- Avoid baking future ambiguity into a command for short-term convenience. If an
  action may need to evolve independently, give it its own verb instead of
  hiding it inside a broader command.

## Root Command Taxonomy

Root help groups are part of the interface contract. A group name must describe
why the commands belong together, not where the implementation happens to live.

- `Runtime & Operations`: starting, stopping, inspecting, repairing, updating,
  migrating, resetting, or removing the installed runtime and its operational
  state. This group owns service lifecycle, logs, health/status, metrics,
  version/update/upgrade, migration/reset/uninstall, and mechanic maintenance.
- `Configuration, Identity & Security`: local operator configuration,
  credentials, access boundaries, workspace initialization, profiles, provider
  auth, wallet configuration, and security audit surfaces.
- `Agent Intelligence & Resources`: intelligence resources and cognition
  surfaces: model catalogs/routes, agent roster and agency controls, sessions,
  memory, skills, plugins, MCP servers, ingestion, and provider circuit state.
- `Automation & Channels`: scheduled/proactive work and communications or media
  channels, including cron/schedule, channel adapters, voice, and camera.
- `Administration`: administrative roster/account/authority operations that are
  not ordinary runtime maintenance. Do not use this group as a catch-all for
  upgrades, database repair, data migration, or operational inspection.
- `Help`: completion and help-only support commands.

Mechanic is the canonical home for runtime diagnostics and repair actions.
`roboticus mechanic check` validates health and `roboticus mechanic --repair`
performs database maintenance (integrity check, FTS rebuild, stale-data prune,
vacuum) — routed through the running daemon when one is up. The former `defrag`
subcommand is retired: its DB maintenance is folded into `mechanic --repair`,
and its code-quality scanner is a dev/CI tool run via `go run ./scripts/codescan`
(not a shipped agent command).

## Defaults And Discovery

- Defaults should make the common safe path short.
- Dangerous, expensive, destructive, or authority-raising operations require
  explicit flags or confirmation.
- Help text should show common commands first, then advanced options.
- Command-specific help should include at least one real example when the
  command is not self-evident.
- If a command needs configuration before it can work, the failure should name
  the missing configuration and the next command or UI path to fix it.

## Destructive Operation Prompts

Destructive prompts are safety controls, not decoration. They must be explicit,
consistent, and reserved for operations where a mistaken confirmation has a
large blast radius.

Extra confirmation is required for:

- deleting all runtime data or broad classes of persisted state
- uninstalling the runtime or removing the instance directory
- removing an installed plugin directory or other executable/runtime extension
- authority-raising configuration changes, including agency/autonomy increases
- expensive or externally visible actions when no safer dry-run path exists

Extra confirmation is not automatically required for every narrow `delete`
verb. For scoped resources such as one cron job or one session, the explicit
`delete <id>` command is the operator intent unless the command deletes more
than the named resource or has unusual side effects. If a narrow delete grows
broader later, it must be reclassified.

Prompt rules:

- Use shared CLI theme primitives, not one-off `WARNING:` strings.
- Name the action, target, impact, and bypass flag where one exists.
- Use a typed phrase such as `YES` for broad destructive actions. Use `[y/N]`
  only for lower-blast-radius service-manager actions.
- `--yes` may skip the prompt only when the command help clearly says it skips
  a dangerous confirmation and only when the operation was already explicitly
  requested on the command line.
- `--json` changes result rendering, not the safety requirement. A destructive
  command must not become silently non-interactive just because structured
  output was requested.
- Canned failure text from the framework must not use first person. Human
  prompts should use operator-facing language such as `Action`, `Target`,
  `Impact`, and `Confirm`.

## Go Implementation Conventions

- Keep Cobra command handlers thin. They parse flags, invoke shared services,
  and render results.
- Use Viper/config consistently, but do not let presentation code mutate runtime
  configuration directly.
- Centralize reusable theme primitives in `internal/core` before applying them
  in command packages. Shared colors, section markers, field labels, table
  rules, qualitative grade colors, status colors, and spinner styling belong at
  the core theme seam; command packages may own domain-specific column widths
  and row content, but not the global visual language.
- Current shared primitives live in `internal/core/style.go`: section lines,
  aligned field lines, compact tables, visible-width calculation, ANSI
  stripping, field wrapping, role labels, status colors, and qualitative grade
  colors. New human-facing command output should use these primitives before
  adding local formatting helpers.
- Destructive prompts should use shared confirmation helpers in
  `cmd/internal/cmdutil` so risk wording, typed confirmation, and abort behavior
  do not fork by command package.
- Command packages should resolve the current CLI theme through
  `cmd/internal/cmdutil.CLITheme()` rather than constructing their own Viper
  theme bridge. Shared table output should use `cmdutil.OutputTable()` or the
  underlying `core.Theme.CLITable()` when a command needs explicit control over
  column alignment.
- Treat timeouts and cancellation as first-class user-facing states.
- Build and test output on macOS, Linux, and Windows paths where layout or
  instructions differ.
- Error paths should be reportable: include a concise explanation, an actionable
  next command when available, and enough diagnostic context for a bug report
  without dumping stack traces by default.

## Documentation And Examples

The CLI should carry enough documentation for discovery:

- `--help` remains concise but useful.
- Complex workflows should include examples.
- Operator setup and troubleshooting should link to wiki/repository docs.
- Documentation pages may show real command output, but those examples must be
  refreshed when the output contract changes.

## Structured Output

Human output and structured output are separate contracts.

- `--json` is the preferred machine-readable output mode.
- Future table-heavy surfaces may add `--plain`, `--wide`, CSV, or TSV only when
  there is a real scripting or spreadsheet use case.
- Decorative sections, wrapping, color, and symbols must not leak into JSON.
- Persisted evidence and RCA data are authoritative; terminal formatting is a
  presentation layer.

## Release Gate

Before release, new or materially changed CLI output must be checked against
this document:

- Does the output have a clear visual hierarchy?
- Is the most important information easy to find first?
- Are status, risk, action, and next step distinguishable?
- Is any text redundant because another column already conveys it?
- Does non-TTY or machine-readable output remain stable?
- Are command words, field labels, and status labels consistent with existing
  Roboticus vocabulary?
