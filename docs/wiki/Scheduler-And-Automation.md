# Scheduler And Automation

Roboticus scheduled work is runtime-owned. The scheduler decides when durable
jobs are due, executes them through the normal runtime path, and records
evidence. The dashboard, CLI, TUI, and external integrations are control
surfaces; they do not own scheduler business logic.

Natural-language requests to inspect, create, pause, or delete schedules route
through `CronTool` in the normal agent loop rather than a brittle direct
shortcut. Scheduled cron jobs and proactive agency runs tag their context as
background callers so they yield to interactive user turns on local models
(`turnPriority`).

## Cron Jobs

Cron jobs define repeated work. A job should include:

- a clear name
- an explicit schedule
- the task or prompt to run
- enabled or paused state
- notification or delivery expectations

If a job exists but the user did not receive the expected result, the useful
diagnostic question is not only "is the job configured?" It is:

- Was the scheduler running when the job became due?
- Was the job picked up?
- Did execution start?
- Did the pipeline complete?
- Was the result routed to the expected channel?
- Did notification emission succeed?

## Catch-Up And Run-Now

Missed work should be handled by the runtime scheduler service. Dashboard
controls and CLI commands should call the same scheduler execution path instead
of reimplementing job logic.

When Roboticus catches up a job or runs a job manually, the result should be
distinguishable from the original scheduled run in logs and evidence.

## Dashboard Controls

The dashboard must not call Roboticus REST APIs for its own scheduler controls.
Internal dashboard controls use runtime websocket/control seams. Public REST
routes exist for external integration clients only.

If a scheduler control is not yet implemented in the dashboard, the UI should
say that clearly and point the operator to the CLI rather than pretending a
button worked.

## Troubleshooting

For missed jobs:

- Check daemon uptime and scheduler logs around the due time.
- Check job run history, not only job definitions.
- Check pipeline traces for execution failures.
- Check provider health and funding if the job required an LLM.
- Check channel delivery logs if execution completed but no notification
  arrived.
- Check for duplicate jobs with similar names and schedules.

For duplicate cron jobs, compare the actual prompt/task payload and delivery
target before deleting anything. Similar names are evidence of possible
redundancy, not proof.
