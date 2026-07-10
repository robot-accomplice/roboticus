# checkpoints (Coder -> all)  |  swarm: roboticus-v160  |  orchestrator+subagents

cp-0  2026-07-10T13:32:24Z  ORCHESTRATOR  [swarm stood up]
  Repurposed .swarm/ from the parked path-B-local-primary swarm (operator confirmed). Config +
  orchestrator standing-obligation written; bus reset. Live instance = ~/.roboticus-dev (from source).
  PLAN:
   - Arc A (blocked on chips): integrate the 4 mechanic-remediation chip branches as ONE frozen set,
     then review fan-out + live Prober tick before develop. Chips + branches:
       progress       jm/laughing-dhawan-f3520c    (DONE, PR incoming)
       granular-apply jm/compassionate-leakey-0045db (redirected: synchronous confirm, shared data-model, no daemon dep)
       sqlite-busy     jm/heuristic-lederberg-3890eb (contention-tolerant direct write, daemon-independent)
       manual-action   jm/inspiring-golick-823c77   (findings-as-confirmable-actions)
     Rebase base = progress (touches shell.go/runner.go first). Await all 4 before integrating.
   - Arc B: v1.6.0 build — tool-invocation reliability (#1), generic PendingAction queue, native
     actuation, control/monitoring, native governance.

coord-1  2026-07-10T13:41:54Z  ORCHESTRATOR  [Arc A sequencing decisions]
  granular-apply chip reported: synchronous per-domain/per-item confirm built, shouldApply gate
  UNCHANGED, daemon-independent, gates green. Two deltas resolved:
   - SHARED TYPE: generic PendingAction{tool_call|inference_egress|external_action|mechanic_apply} is
     Arc B (approval-queue) work, NOT the mechanic's. Arc A keeps the mechanic-native Action{Key}+
     Selection model (clean/green). Convergence onto the generic type DEFERRED to Arc B (mapping proven
     clean; Rule 16 justified — type doesn't exist yet, building now couples A->B + blocks the fix).
   - WRITE PATH: sqlite-busy chip OWNS the contention-tolerant write (busy_timeout+retry on the mechanic
     store-open). granular-apply CONSUMES it (no duplicate). Daemon NOT a dependency (operator guardrail).
  INTEGRATION ORDER onto swarm/roboticus-v160/work: progress -> sqlite-busy -> granular-apply -> manual-action.
  Chips commit to their branches (SHA to integrate); NO push/PR/merge-to-develop; swarm integrates.

ready-granular  2026-07-10T13:45:56Z  ORCHESTRATOR  [chip committed for integration]
  granular-apply: SHA 051c884a on jm/compassionate-leakey-0045db (local, not pushed). Confirmed: no
  store-open code (clean rebase onto sqlite-busy), native action model kept. 15 files internal/mechanic
  + cmd/admin, gates green. Wants a ping only if the merged-set contention run surfaces an apply-path issue.
  ARC A READINESS: progress DONE(#240 open) · granular-apply DONE(051c884a) · sqlite-busy PENDING · manual-action PENDING.  (2/4)

coord-2  2026-07-10T14:00:17Z  ORCHESTRATOR  [manual-action convergence resolved -> single-writer integration]
  manual-action (jm/inspiring-golick-823c77, uncommitted, 12 files, green): fixed the bundled-llama.cpp
  FALSE POSITIVE at DETECTION (config_dead_refs.go counts synthetic bundled-llama.cpp when
  local_chat_host.enable) — the Duncan "dead provider" flag was a false alarm; config is FINE. Plus
  security-repair primitives (enable-sandbox / rate-limiting+seed / DKIM, backup-first surgical TOML)
  + Action.Remediation exact-steps.
  DECISIONS (I own conflict resolution at integration, chips do NOT cross-rebase):
   - Confirm surface = granular-apply's per-item Action{Key}+Selection walk. manual-action's OLD
     confirm-all gate is dropped at integration; its findings route through the walk.
   - security_domain.go (COLLISION both chips): security findings INDIVIDUALLY actionable
     (manual-action model) > granular-apply's shared all-or-nothing key. act-not-punt.
   - config-file-perms: PERFORM chmod on approve (backup-first action), NOT a manual step. Remediation
     exact-steps reserved for truly-unperformable (secrets user must supply, OS/net-owned bind/exposure).
   - generic kind-tagged PendingAction type = Arc B (deferred); Arc A uses mechanic-native Action.
  READINESS: progress DONE(#240) · granular-apply DONE(051c884a) · manual-action COMMITTING · sqlite-busy PENDING (long pole).

rca-sqlitebusy  2026-07-10T14:30:06Z  ORCHESTRATOR  [Rule-17 correction accepted]
  sqlite-busy chip REPRODUCED from recorded state: db.Open ALREADY sets busy_timeout=30000 and it
  ENGAGES cross-connection (2nd writer waits 2.05s then succeeds). So the premise "busy_timeout=0, fix
  is 0->seconds" is WRONG at HEAD. RESIDUAL SQLITE_BUSY = daemon held the WAL writer >30s (heavy
  maintenance/consolidation/VACUUM). FIX (approved): bounded retry-backoff TAIL defense on top of the
  30s + REMOVE the daemon-routing write path the chip had built (remove-dead) + per-item resilience.
  Shared primitive: db.Store.ExecContextRetry (new internal/db/busy_retry.go); I route mechanic apply
  writes (granular-apply + manual-action) through it at integration. Supersedes Jon's earlier
  AskUserQuestion pick (whole-pass daemon-routing) per his later no-daemon-dependency correction.
