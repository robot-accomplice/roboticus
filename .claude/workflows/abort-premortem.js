export const meta = {
  name: 'abort-premortem',
  description: 'ABORT premortem: five independent stations poll GO/NO-GO on a frozen release tree',
  whenToUse: 'Before tagging a release, on the FROZEN branch. It is an adversarial READ and needs no host, no ports and no instance, so it may run CONCURRENTLY with a soak. Never kill a running soak to restore the ordering.',
  phases: [
    { title: 'Stations', detail: 'five independent adversarial stations, verdicts recorded verbatim' },
    { title: 'Board', detail: 'failure review board and the Go/No-Go poll' },
  ],
}

const REPO = '/Users/jmachen/code/roboticus'
const SHA = (args && args.sha) || "HEAD"
const VERSION = (args && args.version) || 'v1.7.0'

const COMMON = `ABORT premortem for roboticus ${VERSION} at FROZEN HEAD ${SHA}. REPO: ${REPO}.

A RELEASE SOAK IS RUNNING RIGHT NOW on this machine, against this working tree. That constrains
you absolutely:
- READ ONLY. Do not modify any file. The soak COMPILES FROM THE WORKING TREE at each stage, so
  an edit corrupts stages that have not run yet.
- Do NOT run the test suite, builds, fuzzers, or anything CPU-heavy. The soak has latency
  budgets and stages that fail on load; stealing CPU would manufacture a failure and make the
  soak measure you instead of the product.
- Do NOT start a daemon, bind a port, or touch ~/.roboticus (PRODUCTION) or ~/.roboticus-dev.
- Cheap, targeted reads are fine: git, grep, reading files, jq over docs/architext/data.

This is an adversarial READ of the frozen tree. That is why it can run alongside a soak at all.

YOUR STANCE: assume this release ALREADY FAILED in production. Work backwards to what did it.
You are not looking for a balanced assessment. You are looking for the one thing that, if
shipped, you would most regret.

RULES:
- Quote file:line. A claim without evidence from this tree is not a finding.
- ONE blocking issue per station, the single worst. Not a list.
- Distinguish CONFIRMED from SUSPECTED and do not inflate.
- If you find nothing blocking, return GO and say so plainly. A manufactured concern spends the
  credibility every later finding needs.
- The previous premortem (2026-07-30, HEAD 2f9f2c6b) returned NO-GO. Two stations then corrected
  the review charter itself: there is NO wazero/WASM plugin host in this tree; plugins are
  OS-sandboxed child processes. The orchestrator had asserted that hazard from context and was
  wrong. If any premise in this brief is false about the tree, SAY SO — correcting the charter
  is a valid and valuable station output.`

const SCHEMA = {
  type: 'object', additionalProperties: false,
  required: ['station', 'verdict', 'blocking_issue', 'evidence', 'confidence'],
  properties: {
    station: { type: 'string' },
    verdict: { enum: ['GO', 'GO-WITH-CONDITIONS', 'NO-GO'] },
    blocking_issue: { type: 'string', description: 'the SINGLE worst; "none" if GO' },
    evidence: { type: 'string', description: 'file:line and what you ran' },
    confidence: { type: 'integer', minimum: 0, maximum: 10 },
    charter_correction: { type: 'string', description: 'a premise in the brief that is false about this tree, or ""' },
  },
}

const STATIONS = [
  { key: 'attacker', prompt: `${COMMON}

STATION: ATTACKER. You want to make this thing do something it must not.

Prompt injection through any ingested surface; the tool policy chain and whether a deny can be
bypassed or is applied at one site of a sink with several; authority and RBAC; secret and key
handling; the browser actuation path; anything that parses untrusted input. Look for a guard
sited where the author was looking rather than at the sink.` },

  { key: 'worst-case-customer', prompt: `${COMMON}

STATION: WORST-CASE CUSTOMER. You installed this, it misbehaved, and you are furious.

What does the product CLAIM versus what does it do? Check README, docs/, the release notes, and
docs/architext/data (which the agent reads back to answer operator questions, so a false claim
there reaches a human as an answer). Check Release Truth status fields against reality, and
whether any collateral cites gate evidence from a superseded freeze. A stale claim about the
release's own readiness is squarely yours.` },

  { key: 'resource-auditor', prompt: `${COMMON}

STATION: RESOURCE AUDITOR. Money, data, and irreversibility.

Anything that spends, deletes, overwrites or rewrites: the wallet and x402 paths, spend caps,
destructive defaults (a --dry-run that defaults to false), migrations, retention and reclaim,
anything that regrades or rewrites persisted rows in place. The previous premortem's dealbreaker
was exactly this shape: a rescore that destructively regraded rows under deprecated lexicons, by
default. Check whether that class recurs anywhere.` },

  { key: 'future-me', prompt: `${COMMON}

STATION: FUTURE ME. You maintain this in six months with no memory of today.

What will be undebuggable? Missing recorded state at a failure surface, a swallowed advisory, a
log that reaches nobody, instrumentation on the success path only. Also: what has been added
that nothing reaches, and what is documented that does not exist? This release added a gate
registry and a soak-harness invariant; check they are wired and honest rather than scaffolding.` },

  { key: 'domain-integrity', prompt: `${COMMON}

STATION: DOMAIN / INTEGRITY. Correctness under concurrency and shutdown.

Goroutine lifetimes and context rooting (the previous premortem found d.bgWorker rooted in
context.Background(), so shutdown cancellation never reached an in-flight turn); locks held
across network calls; races the -race detector would catch; ordering assumptions between
subsystems. Note that CI's -race suite passed at this HEAD (95 ok / 0 FAIL) after a fix to
internal/proc, so a race you claim must be argued from the code, not from a test run.` },
]

phase('Stations')
const verdicts = (await parallel(
  STATIONS.map(s => () => agent(s.prompt, { label: `station:${s.key}`, phase: 'Stations', schema: SCHEMA }))
)).filter(Boolean)

const nogo = verdicts.filter(v => v.verdict === 'NO-GO')
log(`${verdicts.length}/5 stations reported; ${nogo.length} NO-GO`)

phase('Board')
const board = await agent(`${COMMON}

You are the FAILURE REVIEW BOARD and you run the Go/No-Go poll.

Station verdicts, recorded VERBATIM (they are never averaged):

${JSON.stringify(verdicts, null, 2)}

Verify the load-bearing claims YOURSELF against the tree. A station's finding that does not
survive your check must be downgraded and named as downgraded — the previous round had two
stations correct the charter itself, and that correction was worth more than either verdict.

Produce, in this order:
1. RANKED failure modes across all stations
2. ROOT-CAUSE CLUSTERS (several findings usually share one cause)
3. THE ONE FIX that most reduces risk
4. ACCEPTABLE RISKS, each with its justification
5. DEALBREAKER, if there is one
6. Confidence 0-10, and the FINAL VERDICT

A NO-GO here blocks the tag. Per the standing rule it would also block the soak — but a soak is
ALREADY RUNNING, and it must NOT be killed to honour that ordering: the ordering exists to avoid
spending a soak cycle on a known-broken change, and killing a running soak spends exactly that
cycle. If you return NO-GO, say whether the finding invalidates the soak's EVIDENCE (in which
case the run is worthless and should be stopped) or merely blocks the tag (in which case let it
finish; its data is still good).

Be terse and concrete. The reader is mid-release.`, { label: 'board:go-no-go', phase: 'Board', schema: {
    type: 'object', additionalProperties: false,
    required: ['verdict', 'confidence', 'dealbreaker', 'the_one_fix', 'summary', 'soak_evidence_invalidated'],
    properties: {
      verdict: { enum: ['GO', 'GO-WITH-CONDITIONS', 'NO-GO'] },
      confidence: { type: 'integer', minimum: 0, maximum: 10 },
      dealbreaker: { type: 'string' },
      the_one_fix: { type: 'string' },
      summary: { type: 'string' },
      soak_evidence_invalidated: { type: 'boolean' },
      downgraded: { type: 'string' },
    },
  } })

return { sha: SHA, version: VERSION, stations: verdicts, board }
