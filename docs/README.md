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

## Normative architecture and policy

| Document | Notes |
|----------|--------|
| [ARCHITECTURE.md](../ARCHITECTURE.md) | Principles; conflicts resolved in favor of this doc |
| [architecture_rules.md](../architecture_rules.md) | Enforceable rules; visual companion: [architecture-rules-diagrams.md](architecture-rules-diagrams.md) |
| [docs/architecture-rules-diagrams.md](architecture-rules-diagrams.md) | **Canonical** C4, ownership views, and consolidated supplementary diagrams (appendix) |
| [docs/architecture-gap-report.md](architecture-gap-report.md) | Go vs Rust parity ledger (living); update when seams change |
| [docs/memory-architecture-spec.md](memory-architecture-spec.md) | Memory subsystem spec |

## Operations and release

| Document | Notes |
|----------|--------|
| [docs/testing/release-procedure.md](testing/release-procedure.md) | **Executable release runbook** — canonical order |
| [docs/release-ceremony.md](release-ceremony.md) | Objectives, control-plane narrative, “why” behind the procedure |
| [docs/releases/versioning-policy.md](releases/versioning-policy.md) | **Normative SemVer policy** for feature, patch, and hotfix release numbering |
| [docs/releases/v1.1.0-release-notes.md](releases/v1.1.0-release-notes.md) | Draft `v1.1.0` release notes and final scorecard landing page |
| [docs/migration-release-policy.md](migration-release-policy.md) | Migration / release policy |
| [docs/operations/LESSONS_LEARNED.md](operations/LESSONS_LEARNED.md) | Operational lessons |
| [docs/operations/HEALTH_CHECK_README.md](operations/HEALTH_CHECK_README.md) | Health check behavior |
| [docs/operations/database-integrity-maintenance.md](operations/database-integrity-maintenance.md) | Database integrity, verified backups, and corruption recovery contract |
| [docs/operations/isolated-test-instance.md](operations/isolated-test-instance.md) | Read-only production health, reusable archives, hydrated test homes, and fresh test homes |
| [docs/operations/mail-integration.md](operations/mail-integration.md) | IMAP, POP3, SMTP, and Proton Bridge-as-local-endpoint setup guidance |
| [docs/operations/v1.1.0-documentation-cleanup-inventory.md](operations/v1.1.0-documentation-cleanup-inventory.md) | `v1.1.0` documentation lifecycle cleanup inventory and disposition rules |
| [docs/operations/v1.1.0-wiki-refresh-inventory.md](operations/v1.1.0-wiki-refresh-inventory.md) | `v1.1.0` wiki refresh ownership map and sync checklist |
| [docs/plans/v1.1.0-roboticus-expert-knowledge.md](plans/v1.1.0-roboticus-expert-knowledge.md) | Source-backed Roboticus product expertise and wiki completeness release gate |
| [docs/product-knowledge/manifest.json](product-knowledge/manifest.json) | Source-backed product knowledge manifest; validated by `internal/productknowledge` |
| [scripts/package-product-knowledge.sh](../scripts/package-product-knowledge.sh) | Builds the registry-published source snapshot for installed product knowledge |
| [docs/plans/future-cloud-backup-local-self-destruct.md](plans/future-cloud-backup-local-self-destruct.md) | Future roadmap intake for encrypted cloud backup, verified restore, and local self-destruct |

`CHANGELOG.md` (repo root) and [docs/releases/](releases/) track shipped versions; release notes per version live under `docs/releases/`.

## Testing and quality

| Area | Entry |
|------|--------|
| Regression inventory | [regression-test-matrix.md](regression-test-matrix.md) |
| Behavioral soak audit | [docs/testing/soak-suite-audit.md](testing/soak-suite-audit.md) |
| Cron/artifact audit | [docs/testing/v1.0.8-cron-delivery-artifact-truth-audit.md](testing/v1.0.8-cron-delivery-artifact-truth-audit.md) |
| Connector business-logic audit | [docs/testing/v1.0.8-connector-business-logic-audit.md](testing/v1.0.8-connector-business-logic-audit.md) |
| Release code audit | [docs/testing/v1.0.8-release-code-audit.md](testing/v1.0.8-release-code-audit.md) |
| v1.1.0 architecture rules audit | [docs/testing/v1.1.0-architecture-rules-audit.md](testing/v1.1.0-architecture-rules-audit.md) |
| v1.1.0 practical DeepSeek media drill | [docs/testing/v1.1.0-practical-deepseek-media-drill.md](testing/v1.1.0-practical-deepseek-media-drill.md) |
| v1.1.0 Windows stale-sidecar drill | [docs/testing/v1.1.0-windows-stale-sidecar-drill.md](testing/v1.1.0-windows-stale-sidecar-drill.md) |
| Deployment / upgrade audit | [docs/testing/v1.0.8-deployment-upgrade-audit.md](testing/v1.0.8-deployment-upgrade-audit.md) |
| Procedures / checklists | [docs/testing/](testing/) |

## Design and security (reference)

| Document | Notes |
|----------|--------|
| [docs/design/README.md](design/README.md) | Capability security design docs index |
| [docs/design/capability_security_model.md](design/capability_security_model.md) | Baseline capability model |
| [docs/design/enhanced_capability_security_model.md](design/enhanced_capability_security_model.md) | Extended / multi-tenant oriented model |

## Plans and roadmaps

| Location | Notes |
|----------|--------|
| [docs/plans/README.md](plans/README.md) | Plan inventory with status |
| [docs/plans/](plans/) | Versioned and topic plans |

## Wiki drafts

| Location | Notes |
|----------|--------|
| [docs/wiki/README.md](wiki/README.md) | Source-controlled user-facing wiki drafts derived from repository docs |

## Historical and migration audit (not day-to-day onboarding)

| Tree | Purpose |
|------|---------|
| [docs/parity-forensics/](parity-forensics/) | Rust-to-Go parity forensics program (durable working set) |
| [docs/round4-exhaustive/](round4-exhaustive/) | Exhaustive audit artifacts |
| [docs/parity-forensics/v1.0.7-roadmap.md](parity-forensics/v1.0.7-roadmap.md) | Older parity roadmap pointer |

## Deprecated / stub paths

| Path | Redirect |
|------|----------|
| [docs/diagrams.md](diagrams.md) | Stub → use [architecture-rules-diagrams.md](architecture-rules-diagrams.md) (appendix) |
| Root `capability_security_model.md`, `enhanced_capability_security_model.md`, `LESSONS_LEARNED.md`, `HEALTH_CHECK_README.md` | Stubs → [docs/design/](design/) or [docs/operations/](operations/) |

## Assistant entrypoints

[AGENTS.md](../AGENTS.md) and [CLAUDE.md](../CLAUDE.md) are thin wrappers that point at **docs/contributing.md** for full detail; keep them in sync with the release checklist there.
