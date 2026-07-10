# Live instance — the running system-under-test and the dynamic-discovery loop

The default swarm reviews a **static diff**: Audit reads the change, QA reasons about it and runs what
it can. That catches a large class of problems and is blind to another — the failures that only appear
in a *running* system: race conditions, state-machine corners, resource and memory leaks, malformed- or
adversarial-traffic handling, auth/session behavior over time, and "works on the diff, dies on the
third request" bugs. For any project that is a service, a stateful app, or otherwise has meaningful
runtime behavior, keep a **live instance running alongside the swarm and attack it every tick.** This
is often the single most valuable operating mode for shakedown-into-remediation work.

This is the pattern to reach for when the user describes "stand up a live instance, have something try
to break it while it runs, and feed the problems it finds back to the coder." It is a first-class mode,
not a footnote in the Antagonist charter.

## The shape of it

Keep one long-lived instance of the software running (dev server, service, container — whatever the
project's run target is). Each tick, **in parallel with the diff review**, a reviewer probes the *live
instance* — sends real and malformed traffic, drives state transitions, exercises concurrency, watches
logs and resource use — and files what it finds as ordinary `F-<id>` findings on the bus. Those flow
through the same triage → RCA → vote → Coder-queue path as diff findings. New problems are *discovered*
dynamically from runtime behavior rather than *derived* from the diff; hence "dynamic discovery."

Runtime findings and static findings reinforce each other: Audit says "this retry has no cap," the
Prober independently shows the instance pinning a CPU under a flaky-dependency test — same root cause,
two directions, high confidence, straight to RCA.

## Who owns the instance

Exactly **one** party owns the live process — starting it, restarting it after new code deploys, and
reporting when it's down. Assign it explicitly:

- **Multi-terminal substrate:** enable the **Prober** specialist (`roles.md`) as its own session. It
  owns the instance and attacks it each tick. (On a small swarm you can fold this into the Antagonist,
  but keep the ownership single and named.)
- **Orchestrator+subagents substrate:** the **orchestrator** owns the process, because the orchestrator
  is the only thing that persists between ticks. Each tick it spawns a Prober *subagent* pointed at the
  live endpoint; the subagent attacks and returns findings, but the long-lived process itself lives with
  the orchestrator. The orchestrator restarts the instance after it deploys new code.

## Register the instance on the bus

The instance is shared state, so treat it like the repo: publish it. Add `instance.md` to the bus and
keep one current record there.

```
.swarm/bus/
└── instance.md        # the live system-under-test registry (one current record)
```

**Instance record** (owner writes; everyone reads):
```
## instance  <iso-timestamp>
status:  up | down | restarting
running-cp: cp-<id>  <commit-sha>      # WHICH code is live right now
url:     <e.g. http://localhost:3000>  # or socket/pid for non-HTTP
start:   <the command that starts it — e.g. "npm run dev">
health:  <one line — last health check result>
notes:   <known-degraded surfaces, seeded state, creds fixture, etc.>
```

**The stale-build guard (the main failure mode of this pattern).** A prober hitting an instance running
*old* code produces false findings and wastes RCA. Prevent it: whenever the Coder/orchestrator deploys
runtime-affecting code, it **restarts the instance and updates `running-cp`**, and the checkpoint entry
notes `instance: redeployed at <sha>`. The Prober checks `running-cp` matches the checkpoint it's
reviewing before it trusts a finding; if they differ, it flags "instance stale" instead of filing bugs.

## Prober loop (per tick)

1. Read the checkpoint and confirm `instance.running-cp` matches it (restart/redeploy if the owner
   hasn't; otherwise flag stale and stop).
2. Attack the live instance against the changed surface *and* its blast radius: valid + malformed +
   adversarial inputs, concurrent/interleaved requests, state transitions, error injection, resource
   watch over sustained load. Reproduce, don't hypothesize.
3. File confirmed runtime failures to `.swarm/bus/inbox/findings/qa.md` (or its own `findings/prober.md`
   if run as a distinct role) in the `F-<id>` format, with the exact request/sequence to reproduce.
4. Post `nil: cp-<id>` if nothing new. Idle (multi-terminal) or return (subagent).

## Config

Gate it — it costs a process slot and tokens every tick, and it's wasted on pure library/algorithm
changes where the diff tells the whole story. In `config.yaml`:

```yaml
roles:
  prober: { model: haiku, enabled: true }   # or fold into antagonist
live_instance:
  enabled: true
  start_cmd: "npm run dev"
  url: "http://localhost:3000"
  restart_on: runtime-affecting-checkpoints   # when to bounce + update running-cp
```

Enable for service/stateful work where runtime behavior is the risk; leave off otherwise. When on, the
live instance is a standing asset of the swarm — registered on the bus, owned by exactly one party,
and kept in lockstep with the code under review.
