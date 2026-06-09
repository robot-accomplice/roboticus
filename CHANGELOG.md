# Changelog

All notable changes to Roboticus are documented here.
Format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).
This project uses [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [1.1.0] - TBD

First minor release after the 1.0.x stabilization line. Theme: agent efficacy
and reach — multimodal surfaces, cross-platform distribution, a hardened
agency/autonomy execution path, and a strengthened memory + embedder
foundation. See `docs/releases/v1.1.0-release-notes.md` for the full notes.
(Ship date set at the release ceremony.)

### Added

- Agency/autonomy: runtime-owned policy and execution seams, discrete control
  levels with conservative defaults, a daily cloud-token budget cap for
  unattended proactive work, agency audit records, and a forgive-only grounding
  judge that reduces guard over-firing without weakening hard-safety guards.
- On-demand tool surface: a small always-native floor plus an embedder-ranked
  catalog hydrated via a `request_tools` meta-tool (removes context-budget
  pressure that previously squeezed out memory).
- Multimodal and channels: cross-platform bundled TTS with an audible voice
  proof, Carbonyl browser runtime backend, camera/bounded-video proof, mail
  support, media device inventory/selection, and canonical multimodal message
  storage.
- Configured-access introspection so capability claims (calendar, mail, …) come
  from runtime state, not installed-skill impressions.
- Centralized CLI design language and benchmark/CLI readability improvements.

### Changed

- Collapsed the two memory tools into a single polymorphic
  `recall_memory(memory_id?, query?)` verb: an id fetches full content, a topic
  returns a ranked preview list, and an id-miss with a topic falls back to
  search. Empty args backfill the query from the last user message. Memory
  tiering is now fully internal — the source tier no longer appears in the tool
  schema, the tool output, or the injected memory index. Recall facts reach the
  verifier via a machine-only `Result.Metadata` envelope, keeping the
  model-facing output de-tiered and legible.
- Embedder foundation: `nomic-embed-text` is embedded with its required
  task-instruction prefixes (in-distribution, stable margins); the ollama
  runtime is pinned and asserted (`models embedder-check` + startup fail loud on
  drift); stored vectors carry an `embedding_version` fingerprint and re-embed
  themselves on a model/prefix/runtime change.
- Internal/API boundary: Roboticus REST APIs are external-integration surfaces
  only; CLI/TUI/internal flows use direct local services and the dashboard uses
  the WebSocket control channel instead of API loopback.
- Consolidated database maintenance into `mechanic --repair`, backed by a single
  `Store.RunMaintenance` (snapshot-safe integrity check, FTS rebuild, stale-data
  prune, vacuum) plus `Store.RunHygiene` (orphan react-traces, false
  capability-denial quarantine, inactive derived-row pruning, quarantine
  retention). When the daemon is running, `mechanic --repair` routes **all**
  repair work through the daemon's own connection over the WS control seam
  (`db.maintenance.run`, online-safe incremental vacuum) instead of opening the
  live database from a second process — removing a cross-process write path that
  was itself an FTS-corruption vector.

### Fixed

- Embedder runtime drift no longer silently degrades behavioral guards (an
  ollama 0.24→0.30 auto-update had shifted `nomic-embed-text` output past a
  calibrated guard floor); resolved by the embedder foundation above plus
  recalibrating the divergence floor against the pinned, prefixed baseline.
- Grounding-loop tool-call turns no longer surface as empty responses, and the
  ReAct loop deadline scales with the model's per-call timeout so slow local
  models are not killed mid-call.
- Normal-surface web evidence delivery: continuation/tool-surface defects,
  transport-header evidence leaks, and source-URL mis-attribution.
- Provider contract/metadata truth and context-capacity error attribution.
- Windows stale-updater repair messaging; installer workspace layout
  initialization; terminal failure presentation (plain voice, no canned jargon).
- Recurring `memory_fts` "corruption" is auto-healed: real fts5 corruption now
  rebuilds the index from the authoritative memory tables (instead of dead-ending
  at `needs_manual_action`), while the heartbeat's snapshot-confirmed health gate
  ignores the transient live-FTS/WAL read races that produced the false positives.
- Cron observability/truth: `/status` reports cron executions (`ran/24h`) so a
  dead scheduler is no longer hidden behind a vacuous "0 failed/24h"; the agent's
  cron inventory now carries real per-job execution status (`last_run`/
  `last_status`/`next_run`) and the agent is steered to report it rather than
  claim jobs are "functioning as designed" without evidence; inert `action:"noop"`
  cron jobs are rejected at the creation boundary.

### Removed

- Retired the `search_memories` tool; all topic recall now flows through
  `recall_memory(query)`.
- Retired the `mechanic defrag` subcommand: its database maintenance is folded
  into `mechanic --repair`, and its code-quality scanner moved to a dev/CI tool
  (`go run ./scripts/codescan`).

## [1.0.12] - 2026-05-08

### Fixed

- Hardened `roboticus upgrade all` against transient GitHub release-asset CDN
  failures by retrying temporary HTTP failures and falling back from
  `browser_download_url` to the GitHub release asset API URL with
  `Accept: application/octet-stream`.
- Added retry/backoff to the public Linux/macOS and Windows bootstrap
  installers so fresh installs do not fail on a single transient
  `SHA256SUMS.txt` or binary download error.
- Added install/update regression coverage for transient asset recovery across
  `upgrade all`, `install.sh`, and `install.ps1`.

## [1.0.11] - 2026-05-07

### Fixed

- Closed the web/chat streaming liveness gap where a turn could be marked
  successful without durable, visible assistant content.
- Made stream finalization pipeline-owned and fail-closed: empty/unusable
  streams now emit typed visible errors instead of persisting blank assistant
  messages.
- Preserved pre-chunk streaming provider errors so credit/quota failures still
  trip the provider credit breaker before falling back.
- Prevented macOS service-install tests from contaminating the operator's real
  LaunchAgent by refusing Go test binaries and explicit missing config paths at
  the daemon install seam.
- Extended the local-state isolation rule from databases to service-manager
  artifacts such as LaunchAgents, pid files, and operator launch logs.
- Routed repairable maintenance `quick_check` failures through the central
  DB-owned derived-structure repair seam before failing heartbeat tasks, while
  preserving fail-closed behavior for authoritative or unknown corruption.
- Raised the CI/release Go toolchain to `1.26.3` so security scans run on the
  standard-library fixes required by `govulncheck`.
- Synchronized daemon startup worker registration with shutdown waiting so
  `Start`/`Stop` remains race-detector clean on macOS service lifecycle tests.

## [1.0.10] - 2026-05-07

### Fixed

- Moved macOS local daemon install/start onto the user LaunchAgent path
  (`~/Library/LaunchAgents`, `gui/$UID`) instead of defaulting local desktop
  installs through root LaunchDaemons.
- Isolated behavior soaks from the operator's live `~/.roboticus/state.db` by
  default and removed report assumptions tied to live DB snapshotting.
- Added mandatory resource-contention warnings and proceed confirmations to
  behavior soaks and model benchmarks, with explicit CI/release overrides.
- Centralized scheduler inventory follow-up projection so observed cron
  evidence is not lost at finalization or misread as a cron-creation request.
- Made stale sidecar repair output actionable by naming blocked paths and
  printing concrete cleanup commands.
- Hardened provider-key alias normalization, OpenAI-compatible tool-call
  history repair, final-model route attribution, and repairable semantic-memory
  derived-index handling.

## [1.0.9] - 2026-05-06

### Fixed

- Published the post-`v1.0.8` behavioral hotfix as `v1.0.9` so installer and
  upgrade flows can resolve a newer binary artifact instead of remaining on the
  original `v1.0.8` tag.
- Hardened the release workflow's changelog validation so release versions are
  matched literally rather than interpreted as regular expressions.
- Added a normative SemVer policy and moved the planned feature slate formerly
  parked after `v1.0.9` to `v1.1.0`; patch numbers remain reserved for
  hotfix-class releases.
- Preserved the final expanded behavior-soak gate evidence for the hotfix:
  `33/33` scenarios passed with all qualitative scorecard families graded `A`.

## [1.0.8] - 2026-05-04

### Changed

- Turned `v1.0.8` into a diagnostic-trust release focused on benchmark/RCA
  truth, direct-measurement discipline, continuity repair, provider wire
  contracts, and operator-facing control-plane honesty.
- Made `web_search` the canonical built-in public-web discovery surface through
  `[web_tools]`, while keeping broader raw-fetch and browser-like capabilities
  explicitly distinct.
- Tightened release and upgrade expectations around version truth, deterministic
  repair semantics, and explicit release-process evidence instead of relying on
  implicit operator assumptions.

### Fixed

- Removed release-critical benchmark CLI loopback through Roboticus `/api/**`
  paths so exercise, rescore, diagnostics, reset, and scorecard flows now use
  local/runtime seams with benchmark-owned labeling and RCA.
- Improved provider/RCA classification for request-shape defects, breaker-open
  conditions, and other non-efficacy failures so they no longer masquerade as
  model unavailability or generic internal errors.
- Hardened behavior/continuity truth around pending-action follow-ups, false
  capability denials, artifact-write proof, and observed-vs-inferred-vs-blocked
  reporting.

## [1.0.7] - 2026-04-23

### Changed

- Turned `v1.0.7` into an explicit behavior-hardening release with canonical
  RCA, focused tool surfaces, stricter artifact/source proof, and cleaner
  retry/replay boundaries instead of continuing to treat repeated agent
  failures as isolated bugs.
- Tightened model/routing truth so lifecycle policy, intent-scoped exercise,
  tool-use evidence, and observed provider/model identity now line up across
  routing, execution, benchmarks, and operator diagnostics.
- Hardened the release/deployment control plane by making release procedure
  explicit, fixing version stamping, removing deprecated Node 20 workflow
  actions, and aligning the declared Go security floor with the toolchain CI
  actually needs.

### Fixed

- Removed several framework-owned false negatives around tool use and authoring
  by adding central tool-I/O normalization, exact artifact proof, source-read
  protection, replay suppression, and authoritative verifier rechecks before
  finalization.
- Fixed multiple observability/RCA truth seams so turn diagnostics, trace flow,
  host-resource evidence, learning/reuse capture, and operator UI all report
  the same causal story instead of drifting into stale fallback or trace-only
  views.
- Closed release-branch and post-merge CI defects uncovered during the
  ceremony, including Linux-specific MCP stderr diagnostics, brittle shell test
  fixtures, unstable pipeline tests, and vulnerable/stale workflow dependencies.

## [1.0.0] - 2026-04-11

### Theme: The Go Rewrite

Complete ground-up rewrite in Go achieving exact feature parity with the Rust
v0.11.4 reference implementation. 140,000 lines of Go, 329 test files, 3,232
test functions, 24/24 packages passing. This is the cutover release.

### Added

- **Go runtime**: Full rewrite from Rust to Go with modernc.org/sqlite (no CGO)
- **ReAct agent loop**: 25-turn state machine with idle detection and loop prevention
- **25-guard output safety pipeline**: Behavioral, truthfulness, quality, and protocol guards
- **Semantic classifier**: Embedding-based guard scoring with 5 exemplar categories (NARRATED_DELEGATION, CAPABILITY_DENIAL, TASK_DEFERRAL, FALSE_COMPLETION, FINANCIAL_ACTION_CLAIM)
- **10+ LLM providers**: OpenAI, Anthropic, Google Gemini, Ollama, OpenRouter, Moonshot, vLLM, llama-cpp, sglang, docker-model-runner
- **6-axis metascore routing**: Efficacy, Cost, Availability, Locality, Confidence, Speed with ML router
- **3-tier semantic cache**: Exact hash, tool-aware TTL, cosine similarity
- **5-tier memory system**: Working, Episodic, Semantic, Procedural, Relationship with FTS5 + HNSW
- **9 channel adapters**: Telegram, Discord (WebSocket gateway), Signal, WhatsApp, Email (OAuth2), Voice, Matrix (E2E), A2A (X25519+AES), Web (WebSocket)
- **Discord WebSocket gateway**: Full lifecycle with heartbeat, identify/resume, MESSAGE_CREATE dispatch, reconnection with backoff
- **Email OAuth2**: XOAUTH2 SASL authentication for Gmail IMAP
- **MCP client/server**: stdio + SSE transports, live-tested with Playwright (21 tools)
- **Revenue scoring algorithm**: 3-component scoring (confidence/effort/risk) with feedback signals
- **Hybrid FTS5+vector search**: FTS5 MATCH combined with cosine similarity via weighted merge
- **Embedded SPA dashboard**: 9,155-line single-page app with routing profile persistence
- **38 CLI commands**: Full operator surface including models exercise/baseline/reset
- **EVM wallet**: secp256k1, EIP-3009, x402 payments, treasury policy
- **Plugin system**: Managed registry with skill pairing and archive packaging
- **TUI**: bubbletea + lipgloss terminal interface
- **4-layer personality**: OS, FIRMWARE, OPERATOR, DIRECTIVES (TOML, hot-reloadable)
- **Parity test suite**: internal/parity/ package verifying resolved gaps against Rust behavior
- **Release footprint document**: docs/releases/v1.0.0-footprint.md tracking all 101 gap closures

### Changed

- **Prompt ordering**: Firmware before personality (matching Rust prompt.rs)
- **Injection defense**: 5 markers (Rust set), full content replacement with flagging instead of silent strip
- **Money type**: Microdollars replaced with cents (i64, Rust parity), saturating arithmetic
- **Embedding format**: JSON text replaced with 4-byte LE IEEE 754 BLOB (Rust parity)
- **N-gram hash**: Byte trigrams replaced with rune trigrams, removed signed projection
- **Stop word list**: Aligned to Rust's 77-word set (was 63 with wrong mix)
- **Shell validation**: Blanket pattern blocking replaced with Rust's specific compound checks
- **Guard behavioral alignment**: TaskDeferral (7 tools + semantic), ExecutionTruth (11 intents + FALSE_COMPLETION), InternalJargon (NARRATED_DELEGATION > 0.8), InternalProtocol (3-category, no bracket markers), DeclaredAction (removed Go-unique indicators)
- **Consolidation constants**: Extracted magic numbers to named constants (DedupJaccardThreshold, DecayFactor, DecayFloor, PromotionGroupThreshold)
- **Config defaults**: Treasury limits aligned to Rust (daily_transfer=2000, hourly=500, reserve=5, inference=50)
- **A2A rate limit**: Zero value means unlimited (was default to 30)
- **Matrix timestamp**: Server TS replaced with local clock (Rust parity: Utc::now())
- **MCP notifications**: Fixed JSON-RPC notification ID bug (notifications must not have "id" field)
- **Skill formatting**: Flat list replaced with nested subsections (### Skill N)

### Fixed

- **Routing profile persistence**: 6-axis profile now stored directly as RoutingProfileData, load prefers persisted values over lossy-derived defaults
- **HNSW index**: BuildFromStore reads embedding_blob (binary LE) instead of nonexistent embedding_json column
- **Post-turn embedding**: Writes binary BLOB format instead of JSON text into BLOB column
- **Consolidation quiescence gate**: Data-moving phases skip when session active within 5 seconds
- **Cron pipeline compliance**: Cron executor uses RunPipeline (was already correct, verified)
