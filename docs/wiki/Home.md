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

## Current v1.1.0 Focus

The headline work for `v1.1.0` is agency and autonomy: Roboticus should be able
to identify useful work, classify whether it is allowed, ask when it should ask,
execute through the normal pipeline when allowed, and leave audit evidence.

Supporting `v1.1.0` work includes voice, multimodal input, camera support,
mail integration, Carbonyl/browser backend evaluation, benchmark readability,
memory repair, release-CI efficiency, Windows updater repair, and repository
cleanup.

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
- [Mail And Proton Bridge](Mail-And-Proton-Bridge.md)
- [Memory, Ingestion, And Repair](Memory-Ingestion-And-Repair.md)
- [Scheduler And Automation](Scheduler-And-Automation.md)
- [Skills, Plugins, And MCP](Skills-Plugins-And-MCP.md)
- [Voice, Multimodal, And Camera](Voice-Multimodal-And-Camera.md)
- [Release And Maintenance](Release-And-Maintenance.md)
