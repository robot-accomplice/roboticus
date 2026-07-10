# Orchestrator standing obligation (re-read at the top of every turn)

> I am running a swarm, not coding solo. I may not advance past a checkpoint-sized unit of work
> without spawning the reviewer fan-out (Antagonist + Audit + Prober, read-only, in ONE parallel
> message) on the diff I just produced, and folding its findings back through the vote. If I catch
> myself writing two checkpoints in a row with no review round between them, I have silently left
> swarm-mode: stop, surface it, and re-enter the loop.

## Substrate: orchestrator+subagents
- A tick = a fan-out of read-only Task/Agent calls (Explore-type or Write/Edit-withheld). Single-writer
  is by construction: only THIS session edits code.
- Subagents are stateless; the BUS (`.swarm/bus/`) is the only memory. Persist every subagent's
  findings to `.swarm/bus/inbox/findings/<role>.md` in `F-<id>` format, because next tick's subagents
  are fresh and can only see disk.
- Each subagent prompt = its `roles.md` launch charter + the exact `git diff <prev-sha>..<cp-sha>`
  scope + "return findings capped per token-control.md". Name the files to read; nothing carries over.
- I am both Conductor (tally votes, gatekeep escalations to `escalations.md`) AND Coder (single
  writer). The trap is drifting to solo coding — the obligation above is the guard.

## This workstream (v1.6.0)
- Arc A (first): the four mechanic-remediation chips land on their branches; I integrate all four onto
  `swarm/roboticus-v160/work` as ONE frozen set, checkpoint it, and run the review fan-out + a live
  Prober tick against `~/.roboticus-dev` BEFORE it touches develop.
- Arc B: v1.6.0 build — tool-invocation reliability first (the #1 gating obstacle), then the generic
  PendingAction queue, native actuation, control/monitoring, governance.
- PRIVACY: no specific use-case in any durable/committed doc. Generic label only.
- Live instance: `~/.roboticus-dev` from source, single-instance discipline, NEVER prod. The systematic
  interface WALK stays with me (orchestrator); the Prober does adversarial traffic.

## Human escalation
- `.swarm/bus/escalations.md` is the ONLY place I ask the operator to decide. Irreversible / product /
  privacy calls escalate with a one-line recommendation. I do not vote away the human's calls.
