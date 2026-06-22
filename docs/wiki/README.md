# Roboticus Wiki Drafts

These files are source-controlled drafts for the public/operator wiki. They are
written for users first, not implementers. The repository docs remain the
source of truth for architecture, release gates, and implementation contracts.

## Pages

| Wiki Page | Source Draft | Repository Sources |
|-----------|--------------|--------------------|
| Home / Start Here | [Home.md](Home.md) | [README.md](../../README.md), [docs/README.md](../README.md) |
| Basic Setup | [Basic-Setup.md](Basic-Setup.md) | [README.md](../../README.md), [configuration.md](../configuration.md), [application-api-boundary-audit.md](../testing/application-api-boundary-audit.md) |
| Agency And Autonomy | [Agency-And-Autonomy.md](Agency-And-Autonomy.md) | [v1.1.0-agent-agency-autonomy.md](../plans/v1.1.0-agent-agency-autonomy.md), [configuration.md](../configuration.md) |
| Browser And Carbonyl | [Browser-And-Carbonyl.md](Browser-And-Carbonyl.md) | [v1.1.0-browser-backend-carbonyl.md](../plans/v1.1.0-browser-backend-carbonyl.md) |
| Interfaces And Observability | [Interfaces-And-Observability.md](Interfaces-And-Observability.md) | [first-party-ui-functionality-audit.md](../testing/first-party-ui-functionality-audit.md), [application-api-boundary-audit.md](../testing/application-api-boundary-audit.md), `roboticus traces --help` |
| Local Models And Hosting | [Local-Models-And-Hosting.md](Local-Models-And-Hosting.md) | `roboticus models --help`, internal/llm/chat_sidecar.go, internal/llm/embedder_sidecar.go, internal/core/bundled_providers.toml |
| Mail And Proton Bridge | [Mail-And-Proton-Bridge.md](Mail-And-Proton-Bridge.md) | [mail-integration.md](../operations/mail-integration.md), [configuration.md](../configuration.md) |
| Mechanic, Maintenance, And Repair | [Mechanic-Maintenance-And-Repair.md](Mechanic-Maintenance-And-Repair.md) | `roboticus mechanic --help`, internal/mechanic/, cmd/admin/mechanic*.go, internal/daemon/daemon_heartbeats.go |
| Memory, Ingestion, And Repair | [Memory-Ingestion-And-Repair.md](Memory-Ingestion-And-Repair.md) | [database-integrity-maintenance.md](../operations/database-integrity-maintenance.md), [isolated-test-instance.md](../operations/isolated-test-instance.md) |
| Operator Identity And Authority | [Operator-Identity-And-Authority.md](Operator-Identity-And-Authority.md) | `roboticus operator --help`, internal/core/security_claim.go, internal/core/types.go |
| Scheduler And Automation | [Scheduler-And-Automation.md](Scheduler-And-Automation.md) | [v1.1.0-dashboard-scheduler-websocket.md](../plans/v1.1.0-dashboard-scheduler-websocket.md), [v1.0.8-cron-delivery-artifact-truth-audit.md](../testing/v1.0.8-cron-delivery-artifact-truth-audit.md) |
| Skills, Plugins, And MCP | [Skills-Plugins-And-MCP.md](Skills-Plugins-And-MCP.md) | [v1.1.0-browser-backend-carbonyl.md](../plans/v1.1.0-browser-backend-carbonyl.md), [first-party-ui-functionality-audit.md](../testing/first-party-ui-functionality-audit.md) |
| Voice, Multimodal, And Camera | [Voice-Multimodal-And-Camera.md](Voice-Multimodal-And-Camera.md) | [v1.1.0-channel-agnostic-voice-io.md](../plans/v1.1.0-channel-agnostic-voice-io.md), [v1.1.0-multimodal-camera-support.md](../plans/v1.1.0-multimodal-camera-support.md) |
| Release And Maintenance | [Release-And-Maintenance.md](Release-And-Maintenance.md) | [release-procedure.md](../testing/release-procedure.md), [database-integrity-maintenance.md](../operations/database-integrity-maintenance.md), [versioning-policy.md](../releases/versioning-policy.md) |

## Sync Rule

Do not edit the live wiki by inventing new behavior. Update the repository docs
first, update these drafts second, then copy/sync to the live wiki.
