---
name: slop-audit
description: Pre-release slop audit. Read the release diff adversarially for work that LOOKS finished and is not — dead-on-arrival features, tests that cannot fail, fabricated claims, guards that guard nothing, speculative surface. Mandatory release gate; run on the frozen release branch before the soak. Always begin with Step 0: load the AI-slop lexicon from the knowledge vault AND refresh it against current web definitions, then write any new class back.
---

# slop-audit

A mandatory pre-release gate. It answers one question about every change in the release:

> **Does this do what it says it does, and does anything call it?**

Slop is not bad style and it is not a linter's job. Slop is work that **looks finished and is not**:
a feature nothing calls, a test that cannot go red, a comment describing behaviour the code does not
have, a guard whose condition can never be true, a metric that measures something other than its
name. Every example in this file is real and shipped in this repository.

The mechanical half is `slop_audit_test.go` (unfinished-work markers, tests with no assertion). Run
it first — it is cheap and it is already ratcheted. **This skill is the judgment half, and it is the
part that finds the expensive defects.** Do not substitute one for the other.

## When

On the **frozen release branch, before the soak**, alongside the ABORT premortem. Slop found after a
soak has already cost a soak cycle; slop found after a tag has shipped.

Also run it after any large single-session burst of work, whether or not a release is near.

## Step 0 — load the language, then refresh it (MANDATORY, both, before reading any code)

Neither of these is optional and neither substitutes for the other. A sweep finds only what its
vocabulary can name, so the vocabulary is loaded first and fed from outside itself.

**1. Consult the knowledge vault.** Read `~/Claude Vault/wiki/practices/ai-slop-lexicon.md` — the
ubiquitous language: every class with its definition, its discriminator against the nearest
neighbouring class, its detection method, and its severity. Then read this repo's own sweep page
(roboticus: `projects/robot-accomplice/roboticus/slop-sweep-2026-07.md`) for the last measured counts
and, more importantly, **the classes recorded CLEAN with the method used** — do not re-spend the
budget there.

**2. Consult the web for current definitions.** Search for how AI slop and AI-generated-code smells
are being defined *now*, and diff what you find against the lexicon. The taxonomy is young and moves.

On the 2026-07-23 roboticus sweep this step earned itself immediately: the external check contributed
nine classes the internal registry could not name — synonym helper, over-defensive boilerplate,
phantom dependency, "almost right" logic, constant stub, cross-language contamination, placeholder
naming, deep nesting, lint-escape — and three of them measured non-zero on the first run.

**Then write back.** Any class the sweep needed and the lexicon lacked gets added to the lexicon with
all three fields and its provenance. Any per-repo count or clean-with-method result goes on that
repo's sweep page, never in the lexicon. A sweep that finds a new class and does not record it has
spent the discovery and kept none of it.

**Status of this skill.** It is on probation as a repo-local skill pending sweeps of **three or more
repositories**; after that, reflect on whether it should be modified, rewritten, or promoted to a
global skill. Until then, keep every judgement in it repo-agnostic and push repo-specific evidence to
the vault, so the comparison across repos is actually possible.

## Scope

The release diff: `git diff <last-release-tag>..HEAD`. Read the whole diff. If it is too large for
one pass, split by directory and cover all of it — a partial audit reported as complete is itself
slop.

## Procedure

### 0. Mechanical pass (cheap, run first)

```bash
go test . -run TestSlopAudit -count=1
```

Then the two questions a linter cannot ask:

```bash
git diff --stat <last-release-tag>..HEAD
git log <last-release-tag>..HEAD --format='%h %s'
```

Any commit whose subject claims a capability is a claim to verify in step 2.

### 1. Dead on arrival — does anything call it?

**The class:** a feature built, unit-tested, documented, and wired to nothing.

**Real instances:** the browser salience ranker shipped with zero production call sites (#331). The
scratchpad distiller was written "for the daemon's maintenance pass" and referenced nowhere outside
its own definition (#349). Both had strong unit tests. Unit tests cannot see that nobody calls the
thing, and grep-verifying a call site is not the same as testing it — a later commit removes the call
and every test stays green.

**For every new exported function, type, config key, domain, tool, and table in the diff:**

```bash
grep -rn "<SymbolName>" --include='*.go' internal/ cmd/ | grep -v _test | grep -v 'func .*<SymbolName>'
```

- Zero non-test callers → **dead on arrival**. Either wire it or delete it. Do not ship it "ready for
  next release": a seam with nothing behind it reads as capability.
- Called, but only from another new thing that is itself uncalled → follow the chain to a real entry
  point (a daemon phase, a route, a tool registration, a heartbeat hook). If the chain never reaches
  one, the whole cluster is dead.
- A new config key: `grep` for a READ of it, not just its definition. A key that is written and never
  read is a knob attached to nothing.

**Then mutation-prove the wiring**, because grep decays: neutralise the call site (`if false &&`),
run the owning package's tests, and confirm something goes red. If everything stays green, the wiring
is untested even though the feature is tested. That is exactly how #331 shipped.

### 2. Fabricated or overstated claims

**The class:** prose that describes behaviour the code does not have. Worse than a missing comment,
because it is load-bearing: the next reader trusts it, and in this project the agent's own
self-knowledge data is read back to answer operator questions.

**Real instances:** the architecture data stated `browser_evaluate` "is default-gated as
RCE-equivalent whenever the browser runtime is enabled" — true only when `approvals.enabled=true`,
which it did not say, on an RCE-equivalent surface (#342). A test named
`TestBundledChatRoute_NotRegisteredWhenDisabledAndNothingListening`, captioned "pins the corrected
rule at the same seam", tested a parallel implementation used only by the benchmark runtime while the
boot path it claimed to cover had no coverage at all (#333). A diagnostic's comment said "without
this the turn looks indistinguishable from a normal success in RCA" — accurate about code that could
never run on the primary path (#338).

**Check every claim the diff makes about itself:**

- **Test names and captions.** Does the test drive the function its name refers to? Open it and
  confirm. `TestBodyLimit_Enforcement` sends no over-limit body.
- **Comments asserting a guarantee** ("always", "never", "regardless of", "cannot"). Find the
  precondition the sentence omits. Every unconditional safety claim has one.
- **Commit messages.** Does the commit do what its subject line says, and only that?
- **`docs/architext/data/**`.** This is what the agent reads to answer questions about itself, so a
  claim here is an answer an operator will be given. Verify against the code, not against another doc.
- **Reported numbers.** Recompute at least one from the raw data. A 43% churn figure in this project
  turned out to be 15–22%: the query counted twelve `{}`-argument reads as duplicates of each other.

### 3. Tests that cannot distinguish the fix from the defect

The mechanical pass catches bodies with no assertion. This step catches the subtler and more common
case: an assertion that passes both before and after the change.

**For every behavioural claim in the diff, mutate the code and confirm the test goes red for the
right reason.** Not "a test fails" — *that* test, with *that* message.

Failure modes seen this release, all of which look fine on the page:

- The assertion targeted a **sibling function** with the same shape (#333).
- The test set **two conditions at once**, so deleting either check left it green.
- The mutation **did not compile**, so the run proved nothing and reported nothing.
- The mutation **did not apply** — the target string had been reformatted — and the green result was
  read as a pass.
- The mutation was **not actually a defect** (`INSERT OR IGNORE` still dedupes), so its passing said
  nothing about the code.

A mutation that comes back green has proved nothing. Say so, fix the mutation, and re-run. Reporting
an unexamined green as a pass is the slop this step exists to catch.

### 4. Guards, caps and branches that cannot fire

**The class:** a protective mechanism whose condition is unreachable, or which is applied at one site
of a class that has several.

**Real instances:** the turn-ceiling diagnostic was nested inside `if guardRetried`, and the code
path that sets the ceiling flag returns before ever setting `GuardRetried` — so on the primary case
it could not run (#338). The wiring domain's findings were computed every heartbeat tick and dropped
on the floor because the `switch` had no case for them (#349).

- For each new `if`, ask what makes the condition true and find the code that does it.
- For each new cap or limit, find the test that exceeds it.
- For each guard added at a call site, **enumerate the siblings**: `grep` for other callers of the
  same sink. This project's single most repeated defect is a protection applied where the author was
  looking rather than to the class. If there is more than one site, the fix belongs at the sink or
  behind an enumeration gate, not repeated by hand.

### 5. Speculative surface

**The class:** configurability, abstraction, and error handling for situations that do not exist.

- A new interface with exactly one implementation and no second one in prospect → inline it.
- A config knob with no operator reason to turn it → constant.
- A parameter every caller passes the same value for → remove it.
- Error handling for a condition the type system already prevents → delete it.

The test: **name the caller that needs the flexibility.** If the answer is "a future one", it is
speculation, and speculation ages into dead code nobody dares remove.

### 6. Duplication introduced by the change

- The same logic written twice in the diff → extract, or say in a comment why the two must differ.
  This project shipped `benchmarkProviders` hand-rolling the mapping that a function documented as
  "the SINGLE source ... so they can never drift" already owned; it had drifted twice (#335).
- A new second implementation of an existing rule → the two will diverge. Pin each where it lives, or
  collapse them, and say which.

### 7. Comment and doc bloat

Signal, not volume. Delete: comments restating the code; docstrings that name a parameter and repeat
its type; ceremonial section headers with one line under them; and any doc file under `docs/plans/`
or named `tmp-*`, which are never committed in this project.

Keep every comment that says **why**, records a rejected alternative, or names a defect the code
prevents. Those are the ones a future reader cannot reconstruct.

## Output

Report findings **most severe first**, each with: file:line, the class from above, the evidence, and
the remediation. Then:

```
SLOP AUDIT — <release>
Diff audited:      <tag>..HEAD, N files, M commits
Mechanical pass:   PASS / FAIL (findings)
Dead on arrival:   N findings
Fabricated claims: N findings
Inert tests:       N findings
Dead guards:       N findings
Speculative:       N findings
Duplication:       N findings
Doc bloat:         N findings

VERDICT: CLEAN / N FINDINGS — <blocking or not, and why>
```

**Verdict rules:**

- Anything in classes 1–4 is **release-blocking**. A dead feature, a false claim, a test that cannot
  fail, and a guard that cannot fire are all defects that ship as capability.
- Classes 5–7 are **fix-now-or-file**: fix in the release if small, or open an issue with the
  justification. Never leave them unremarked, and never mark them deferred without saying why.

Do not soften a finding because you wrote the code. **In the v1.7.0 audit, 11 of 22 findings were the
auditor's own and 9 had been written that same day** — the author's own recent work is the highest-
yield place to look, not the place to skip.

If the audit finds nothing, say so plainly and state what you covered, so "clean" is a claim someone
can check rather than a shrug.
