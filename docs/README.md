# Roboticus documentation

Central index for this repository’s docs. **Normative** items define what you must follow today; **reference** items support audits and deep dives; **historical** items record migration and completed programs.

## Start here

| Order | Document | Role |
|-------|----------|------|
| 1 | [README.md](../README.md) | Product overview, quick facts |
| 2 | [docs/contributing.md](contributing.md) | **Canonical developer guide** (build, test, architecture summary, lessons learned, release pointers) |
| 3 | [ARCHITECTURE.md](../ARCHITECTURE.md) | Architectural principles (source of truth for intent) |
| 4 | [architecture_rules.md](../architecture_rules.md) | RFC 2119 rules + contributor workflow |
| 5 | [docs/configuration.md](configuration.md) | Config fields and validation |
| 6 | [docs/ubiquitous-language.md](ubiquitous-language.md) | Shared vocabulary |

The machine-readable architecture and release source of truth lives under [docs/architext/data/](architext/data/) (validated by `architext validate`).

## Normative architecture and policy

| Document | Notes |
|----------|--------|
| [ARCHITECTURE.md](../ARCHITECTURE.md) | Principles; conflicts resolved in favor of this doc |
| [architecture_rules.md](../architecture_rules.md) | Enforceable rules; visual companion: [architecture-rules-diagrams.md](architecture-rules-diagrams.md) |
| [docs/architecture-rules-diagrams.md](architecture-rules-diagrams.md) | **Canonical** C4, ownership views, and consolidated supplementary diagrams (appendix) |
| [docs/memory-architecture-spec.md](memory-architecture-spec.md) | Memory subsystem spec |

## Operations and release

| Document | Notes |
|----------|--------|
| [docs/testing/release-procedure.md](testing/release-procedure.md) | **Executable release runbook** — canonical order |
| [docs/release-ceremony.md](release-ceremony.md) | Objectives, control-plane narrative, “why” behind the procedure |
| [docs/releases/versioning-policy.md](releases/versioning-policy.md) | **Normative SemVer policy** for feature, patch, and hotfix release numbering |
| [docs/migration-release-policy.md](migration-release-policy.md) | Migration / release policy |
| [docs/operations/LESSONS_LEARNED.md](operations/LESSONS_LEARNED.md) | Operational lessons |
| [docs/operations/HEALTH_CHECK_README.md](operations/HEALTH_CHECK_README.md) | Health check behavior |
| [docs/operations/database-integrity-maintenance.md](operations/database-integrity-maintenance.md) | Database integrity, verified backups, and corruption recovery contract |
| [docs/operations/isolated-test-instance.md](operations/isolated-test-instance.md) | Read-only production health, reusable archives, hydrated test homes, and fresh test homes |
| [docs/operations/mail-integration.md](operations/mail-integration.md) | IMAP, POP3, SMTP, and Proton Bridge-as-local-endpoint setup guidance |
| [docs/product-knowledge/manifest.json](product-knowledge/manifest.json) | Source-backed product knowledge manifest; validated by `internal/productknowledge` |
| [scripts/package-product-knowledge.sh](../scripts/package-product-knowledge.sh) | Builds the registry-published source snapshot for installed product knowledge |

`CHANGELOG.md` (repo root) and [docs/releases/](releases/) track shipped versions; release notes and ABORT reports per version live under `docs/releases/`.

## Testing and quality

| Area | Entry |
|------|--------|
| Regression inventory | [regression-test-matrix.md](regression-test-matrix.md) |
| Feature-complete contract | [feature-complete-checklist.md](feature-complete-checklist.md) |
| Behavioral soak audit | [docs/testing/soak-suite-audit.md](testing/soak-suite-audit.md) |
| Soak test design | [docs/testing/soak-test-design.md](testing/soak-test-design.md) |
| Known model benchmarks | [docs/testing/model-benchmarks.md](testing/model-benchmarks.md) |
| MCP release-blocker checklist | [docs/testing/mcp-release-blocker-checklist.md](testing/mcp-release-blocker-checklist.md) |
| Procedures / checklists / boundary audits | [docs/testing/](testing/) |

## Design and security (reference)

| Document | Notes |
|----------|--------|
| [docs/design/README.md](design/README.md) | Capability security design docs index |
| [docs/design/capability_security_model.md](design/capability_security_model.md) | Baseline capability model |
| [docs/design/enhanced_capability_security_model.md](design/enhanced_capability_security_model.md) | Extended / multi-tenant oriented model |
| [docs/design/cli-design-language.md](design/cli-design-language.md) | CLI output/design language reference |

## Wiki drafts

| Location | Notes |
|----------|--------|
| [docs/wiki/README.md](wiki/README.md) | Source-controlled user-facing wiki drafts derived from repository docs |

## Historical and migration audit (not day-to-day onboarding)

| Tree | Purpose |
|------|---------|
| [docs/parity-forensics/](parity-forensics/) | Rust-to-Go parity forensics program; consistency-checked by `internal/parity` tests |
| [docs/round4-exhaustive/](round4-exhaustive/) | Exhaustive audit artifacts; gap IDs referenced by `internal/parity` |
| [docs/parity-forensics/v1.0.7-roadmap.md](parity-forensics/v1.0.7-roadmap.md) | Older parity roadmap pointer |

## Deprecated / stub paths

| Path | Redirect |
|------|----------|
| [docs/diagrams.md](diagrams.md) | Stub → use [architecture-rules-diagrams.md](architecture-rules-diagrams.md) (appendix) |

## Assistant entrypoints

[AGENTS.md](../AGENTS.md) and [CLAUDE.md](../CLAUDE.md) are thin wrappers that point at **docs/contributing.md** for full detail; keep them in sync with the release checklist there.
