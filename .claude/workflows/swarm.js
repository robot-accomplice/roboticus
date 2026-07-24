export const meta = {
  name: 'swarm',
  description: 'Single-writer build loop with parallel adversarial review, confidence-gated voting, bounded rounds',
  phases: [
    { title: 'Implement', detail: 'one writer builds the change and commits' },
    { title: 'Review', detail: 'parallel reviewers on distinct lenses read the diff' },
    { title: 'Adjudicate', detail: 'skeptics vote each finding; consensus fixes, split escalates' },
    { title: 'Fix', detail: 'the one writer applies consensus fixes and commits' },
  ],
}

// ---- inputs (via `args`) --------------------------------------------------
// args.task        (string, required) - what to build/change, or "review-only: ..." to skip Implement
// args.base        (string) - commit reviewers diff against; default the repo HEAD at author time,
//                             which the caller passes in since Date/git are not available in-script
// args.head        (string) - for review-only runs, the commit to review up to (default: same as produced)
// args.maxRounds   (number) - review rounds ceiling (default 3)
// args.skeptics    (number) - adversarial voters per finding (default 5)
// args.includePerformance (bool) - add a performance lens (default false)
// args.gate        (string) - the shell gate a fix must keep green (default the repo's just lint + go test)
// The runtime sometimes delivers `args` as a JSON-encoded STRING rather than a parsed object
// (observed for longer arg payloads), which left args.task undefined and failed the run at the
// guard below. Accept either: parse a string, unwrap a common { args: {...} } / { input: {...} }
// nesting, and only then read fields. This is the fix that makes /swarm robust to how args arrive.
let A = args
if (typeof A === 'string') {
  const s = A.trim()
  if (!s) throw new Error('swarm: args was an empty string; pass { task, base, ... }')
  try { A = JSON.parse(s) } catch (e) {
    throw new Error('swarm: args arrived as a string that is not JSON (' + e.message + '); first 80 chars: ' + s.slice(0, 80))
  }
}
if (A && typeof A === 'object' && A.args && typeof A.args === 'object') A = A.args
if (A && typeof A === 'object' && A.input && typeof A.input === 'object') A = A.input

const task = (A && A.task) || ''
const reviewOnly = /^review-only:/i.test(task)
const base = (A && A.base) || ''
const maxRounds = (A && A.maxRounds) || 3
const skeptics = (A && A.skeptics) || 5
const includePerformance = !!(A && A.includePerformance)
const gate = (A && A.gate) || 'just lint && go test -timeout 20m ./...'

if (!task) {
  const shape = typeof args + (args && typeof args === 'object' ? ' keys=' + Object.keys(args).join(',') : '')
  throw new Error('swarm: args.task is required (received args as ' + shape + ')')
}
if (!base) throw new Error('swarm: args.base is required (caller supplies the commit reviewers diff against)')

// ---- schemas --------------------------------------------------------------
const IMPL = {
  type: 'object', additionalProperties: false,
  required: ['head', 'summary', 'commits'],
  properties: {
    head: { type: 'string', description: 'short SHA of the last commit produced' },
    commits: { type: 'array', items: { type: 'string' }, description: 'short SHAs produced, oldest first' },
    summary: { type: 'string', description: 'one paragraph: what shipped' },
    concerns: { type: 'array', items: { type: 'string' } },
    gateGreen: { type: 'boolean', description: 'did the gate pass at head' },
  },
}
// Kept flat and permissive on purpose: strict schemas (additionalProperties:false, enums,
// integer-typed line) make schema-mode agents burn their retry cap on a complex review output.
const FINDINGS = {
  type: 'object',
  required: ['findings'],
  properties: {
    findings: {
      type: 'array',
      items: {
        type: 'object',
        required: ['severity', 'file', 'claim', 'evidence'],
        properties: {
          severity: { type: 'string', description: 'critical | important | minor' },
          file: { type: 'string' },
          line: { type: 'string', description: 'line or range, optional' },
          claim: { type: 'string', description: 'the defect in one sentence' },
          evidence: { type: 'string', description: 'max 3 sentences, from the diff' },
          failureScenario: { type: 'string', description: 'concrete inputs -> wrong result' },
        },
      },
    },
  },
}
const VOTE = {
  type: 'object',
  required: ['real', 'confidence', 'reason'],
  properties: {
    real: { type: 'boolean', description: 'true only if reproduced/derivable from the diff, not plausibility' },
    confidence: { type: 'number', description: '0..1' },
    reason: { type: 'string', description: 'one sentence; cite the diff line if real' },
  },
}

const LENSES = [
  { key: 'correctness', prompt: 'Correctness and resource safety: wrong output, crashes, hangs (unbounded waits), goroutine/process/fd leaks, zombies, races, nil derefs, off-by-one. A concurrency or subprocess change is your priority.' },
  { key: 'transparency', prompt: "This repo's transparency principles: status must not lie, no silent failures, no silent fallback (e.g. local->cloud), every output names the engine/model that produced it, a guard must not be a gated empty seam, and a claim in docs/Architext must match the code. Flag any place the surface claims more than the code delivers." },
  { key: 'tests', prompt: 'Test hygiene: a test that cannot fail (asserts nothing, or passes against a broken implementation), the wire that delivers the change pinned by no test, a mutation that stays green. For each suspect test name the mutation that SHOULD redden it and does not.' },
  { key: 'portability', prompt: 'Cross-platform and build integrity: cgo/darwin gating, non-target builds still compile, magic literals instead of named constants, files over 500 lines, dead exported symbols, TODO/FIXME/HACK/STUB markers (including the prose word "stub").' },
  { key: 'security', prompt: 'Security-sensitive surface: secret/key handling, subprocess argv from model-supplied input, sandbox/permission boundaries, injection, TCC/entitlement handling. High-confidence findings only.' },
]
if (includePerformance) {
  LENSES.push({ key: 'performance', prompt: 'Performance: needless per-call work on a hot/recurring path, unbounded growth, an O(n^2) where n is unbounded, a blocking call in a latency path. Only if it would matter at real scale.' })
}

// ---- implement ------------------------------------------------------------
let head = (args && args.head) || base
let implSummary = 'review-only: no implementation phase'
let producedCommits = []
if (!reviewOnly) {
  phase('Implement')
  const impl = await agent(
    `You are the SINGLE WRITER in a swarm. Implement this task in the git repo at /Users/jmachen/code/roboticus (branch swarm/roboticus-v170/work), working ONLY there.

TASK:
${task}

RULES:
- Strict TDD: write the failing test, confirm RED, implement, confirm GREEN, commit. Prove each mutation.
- Follow the repo's plans/specs referenced in the task; match existing patterns.
- The gate that must be green before you finish: ${gate}
- Binding: no em-dashes in Go comments; no TODO/FIXME/HACK/XXX/STUB (nor the prose word "stub"); no time.Sleep in tests; every test asserts; non-test Go files under 500 lines; every exported symbol referenced; Architext data staged with structural changes (architext validate; never doctor --yes alongside an edit).
- Commit your work (one or more commits). Do NOT push.
Report the head short SHA, the commits produced, whether the gate is green at head, a one-paragraph summary, and concerns.`,
    { label: 'implement', phase: 'Implement', schema: IMPL, effort: 'high' },
  )
  if (impl) {
    head = impl.head || head
    producedCommits = impl.commits || []
    implSummary = impl.summary || implSummary
    log(`implemented -> ${head}${impl.gateGreen ? ' (gate green)' : ' (GATE NOT GREEN - review will bite)'}`)
  } else {
    log('implement agent returned null; proceeding to review whatever is at head')
  }
}

// ---- review + adjudicate + fix loop --------------------------------------
const seen = new Set()          // finding ids ever surfaced (incl. refuted) - dedupe so loops run dry
const escalations = []          // split votes -> options memo for the human
const fixedByRound = []         // per-round record of what was fixed
let dryRounds = 0

for (let round = 1; round <= maxRounds; round++) {
  phase('Review')
  const diffRange = `${base}..${head}`
  const reviews = await parallel(LENSES.map((lens) => () =>
    agent(
      `You are a READ-ONLY reviewer. Run \`git diff ${diffRange}\` ONCE and review from that output. Do NOT spelunk the wider repo - at most open one file to confirm a call site a changed line depends on. Do not modify any file. Keep tool use minimal; then emit your findings.

LENS: ${lens.prompt}

Return at most 8 findings, each with severity (critical|important|minor), file, optional line, a one-sentence claim, evidence of at most 3 sentences taken from the diff, and a concrete failure scenario. Report a finding ONLY if you can point at the diff line that causes it. No style nits unless they violate a binding gate. If the diff is clean on your lens, return {"findings": []}.`,
      { label: `review:${lens.key}:r${round}`, phase: 'Review', schema: FINDINGS, model: 'sonnet' },
    ).then((r) => ({ lens: lens.key, findings: (r && r.findings) || [] })),
  ))

  const norm = (s) => String(s || '').toLowerCase()
  const sev = (s) => (norm(s).includes('crit') ? 'critical' : norm(s).includes('import') ? 'important' : 'minor')
  const fresh = []
  for (const rv of reviews.filter(Boolean)) {
    for (const f of rv.findings) {
      const key = `${rv.lens}:${norm(f.file)}:${norm(f.claim)}`.slice(0, 120)
      if (seen.has(key)) continue
      seen.add(key)
      fresh.push({ ...f, severity: sev(f.severity), key, lens: rv.lens })
    }
  }
  log(`round ${round}: ${fresh.length} fresh finding(s) across ${LENSES.length} lenses`)
  if (!fresh.length) {
    dryRounds++
    if (dryRounds >= 1) { log(`round ${round}: dry - stopping the loop`); break }
    continue
  }
  dryRounds = 0

  // Adjudicate: N skeptics per finding, each told to REFUTE by default; real only if reproduced from the diff.
  phase('Adjudicate')
  const verdicts = await parallel(fresh.map((f) => () =>
    parallel(Array.from({ length: skeptics }, (_unused, i) => () =>
      agent(
        `You are skeptic ${i + 1} of ${skeptics}. Try to REFUTE this finding against \`git diff ${diffRange}\`. Default real=false unless you can reproduce or directly derive the defect from the diff (not plausibility). This repo has paid for both false positives and confidently-agreed wrong answers - be honest.

FINDING [${f.severity}] ${f.file}${f.line ? ':' + f.line : ''}
Claim: ${f.claim}
Evidence: ${f.evidence}
Failure scenario: ${f.failureScenario || '(none given)'}`,
        { label: `vote:${f.key.slice(0, 40)}:s${i + 1}`, phase: 'Adjudicate', schema: VOTE, model: 'sonnet' },
      ),
    )).then((votes) => {
      const v = votes.filter(Boolean)
      const realCount = v.filter((x) => x.real).length
      const majority = realCount * 2 > v.length
      const tally = `${realCount}/${v.length} real`
      return { finding: f, majority, tally, votes: v }
    }),
  ))

  const consensusReal = []
  for (const vd of verdicts.filter(Boolean)) {
    const f = vd.finding
    if (vd.majority && vd.votes.every((x) => x.real)) {
      consensusReal.push({ ...f, tally: vd.tally })          // unanimous -> fix silently
    } else if (vd.majority) {
      consensusReal.push({ ...f, tally: vd.tally })          // majority-real -> fix silently
    } else if (vd.votes.some((x) => x.real)) {
      // genuine split: some real, some refute -> escalate to the human, do not fix blind
      escalations.push({
        finding: f, tally: vd.tally,
        dissent: vd.votes.map((x) => `${x.real ? 'REAL' : 'refute'}(${x.confidence.toFixed(2)}): ${x.reason}`),
      })
    }
    // all-refute -> dropped silently (stays in `seen` so it never returns)
  }

  const toFix = consensusReal.filter((f) => f.severity === 'critical' || f.severity === 'important')
  const deferredMinor = consensusReal.filter((f) => f.severity === 'minor')

  if (!toFix.length) {
    log(`round ${round}: no consensus critical/important to fix (${deferredMinor.length} minor deferred, ${escalations.length} total escalations)`)
    fixedByRound.push({ round, fixed: [], deferredMinor, escalated: escalations.length })
    if (dryRounds >= 0 && round >= 1 && fresh.length && !toFix.length) break
    continue
  }

  // Fix: the SINGLE WRITER applies the consensus findings, one dispatch with the whole list.
  phase('Fix')
  const brief = toFix.map((f, i) =>
    `${i + 1}. [${f.severity}] ${f.file}${f.line ? ':' + f.line : ''} (${f.tally})\n   ${f.claim}\n   evidence: ${f.evidence}\n   scenario: ${f.failureScenario || '(none)'}`,
  ).join('\n')
  const fix = await agent(
    `You are the SINGLE WRITER. Fix these consensus findings in /Users/jmachen/code/roboticus (branch swarm/roboticus-v170/work). They were confirmed by an adversarial vote, so they are real; fix the CAUSE, not the symptom.

FINDINGS TO FIX:
${brief}

RULES:
- For each, write/adjust a test that goes RED against the current code, then fix, then GREEN - prove the mutation.
- Keep the gate green: ${gate}
- Binding gates: no em-dashes in Go comments; no TODO/FIXME/HACK/XXX/STUB (nor prose "stub"); no time.Sleep in tests; every test asserts; non-test files under 500 lines; Architext staged with structural changes (architext validate; never doctor --yes alongside an edit).
- Commit (one or more commits). Do NOT push.
Report the new head short SHA, commits produced, whether the gate is green, a one-paragraph summary, and any finding you could NOT fix with why.`,
    { label: `fix:r${round}`, phase: 'Fix', schema: IMPL, effort: 'high' },
  )
  if (fix && fix.head) {
    head = fix.head
    producedCommits = producedCommits.concat(fix.commits || [])
    log(`round ${round}: fixed ${toFix.length} -> ${head}`)
  } else {
    log(`round ${round}: fix agent returned no head; stopping to avoid an unverified loop`)
    break
  }
  fixedByRound.push({ round, fixed: toFix.map((f) => `[${f.severity}] ${f.file}: ${f.claim}`), deferredMinor, escalated: escalations.length })
}

// ---- report ---------------------------------------------------------------
return {
  task,
  base,
  head,
  commits: producedCommits,
  implementation: implSummary,
  rounds: fixedByRound,
  escalations: escalations.map((e) => ({
    finding: `[${e.finding.severity}] ${e.finding.file}: ${e.finding.claim}`,
    tally: e.tally,
    dissent: e.dissent,
    recommendation: 'split vote - human decides; see dissent',
  })),
  note: reviewOnly
    ? 'review-only run: no implementation phase'
    : 'implement + adversarial review loop complete',
}
