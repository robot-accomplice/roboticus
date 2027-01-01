# Roboticus Wiki

Roboticus is a local-first AI management runtime. It coordinates models,
memory, tools, scheduled work, channels, browser access, and operator controls
through one runtime pipeline instead of scattering behavior across connectors.

## Start Here

- Install or upgrade Roboticus using the release instructions in the project
  README.
- Configure providers and models before expecting chat responses.
- Use the dashboard for visibility, but treat CLI commands and runtime control
  surfaces as the authority for sensitive operations.
- Keep behavior tests and benchmarks isolated from your production
  `~/.roboticus` state.

## Current Focus

A headline capability (established in `v1.3.0`, extended since) is the multi-domain mechanic: one maintenance and
repair plane that inspects and heals Roboticus across database, config,
workspace, plugins/skills, and security, auto-applying only low-risk database
hygiene and proposing everything sensitive for operator confirmation.

Alongside it: local model hosting and per-use-case model recommendations (the
bundled inference sidecars plus the `roboticus models` family), and a clearer
operator-identity model (claim your own channel to grant it operator authority,
with the former `Creator` level renamed to `Operator`).

Earlier releases established the foundations this builds on: agency and autonomy
(identify useful work, classify whether it is allowed, ask when it should ask,
execute through the normal pipeline, leave audit evidence), voice, multimodal
input, camera support, mail integration, browser backends, and memory repair.

## Important Operator Concepts

- Agency controls how proactively Roboticus looks for useful work.
- Autonomy controls how often Roboticus must ask before acting.
- Connectors transport messages and files. They do not own business logic.
- Every sensitive action should be explainable from runtime policy, telemetry,
  and audit records.
- If a model/provider fails, Roboticus should tell you what failed instead of
  silently ending the turn.

## More Pages

- [Agency And Autonomy](Agency-And-Autonomy.md)
- [Basic Setup](Basic-Setup.md)
- [Browser And Carbonyl](Browser-And-Carbonyl.md)
- [Interfaces And Observability](Interfaces-And-Observability.md)
- [Local Models And Hosting](Local-Models-And-Hosting.md)
- [Mail And Proton Bridge](Mail-And-Proton-Bridge.md)
- [Mechanic, Maintenance, And Repair](Mechanic-Maintenance-And-Repair.md)
- [Memory, Ingestion, And Repair](Memory-Ingestion-And-Repair.md)
- [Operator Identity And Authority](Operator-Identity-And-Authority.md)
- [Scheduler And Automation](Scheduler-And-Automation.md)
- [Skills, Plugins, And MCP](Skills-Plugins-And-MCP.md)
- [Voice, Multimodal, And Camera](Voice-Multimodal-And-Camera.md)
- [Release And Maintenance](Release-And-Maintenance.md)
