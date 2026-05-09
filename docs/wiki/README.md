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
| Mail And Proton Bridge | [Mail-And-Proton-Bridge.md](Mail-And-Proton-Bridge.md) | [mail-integration.md](../operations/mail-integration.md), [configuration.md](../configuration.md) |
| Voice, Multimodal, And Camera | [Voice-Multimodal-And-Camera.md](Voice-Multimodal-And-Camera.md) | [v1.1.0-channel-agnostic-voice-io.md](../plans/v1.1.0-channel-agnostic-voice-io.md), [v1.1.0-multimodal-camera-support.md](../plans/v1.1.0-multimodal-camera-support.md) |
| Release And Maintenance | [Release-And-Maintenance.md](Release-And-Maintenance.md) | [release-procedure.md](../testing/release-procedure.md), [database-integrity-maintenance.md](../operations/database-integrity-maintenance.md), [versioning-policy.md](../releases/versioning-policy.md) |

## Sync Rule

Do not edit the live wiki by inventing new behavior. Update the repository docs
first, update these drafts second, then copy/sync to the live wiki.
