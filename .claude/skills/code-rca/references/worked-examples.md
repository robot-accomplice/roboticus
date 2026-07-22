# RCA skill — worked examples + anti-patterns (draft body)

Source: a single real session, 2026-07-16, Roboticus. Five RCAs stated as fact and later
**refuted**, one that held. Same investigator, same day, same codebase. The difference between
them is the whole content of this skill.

Every quote below is verbatim from recorded state.

---

## Why this section exists

Each false cause below is **coherent, mechanistic, and actionable**. Every one would pass a 5 Whys
review, a fishbone, and a plausibility check by a competent reviewer. Four of them were believed
strongly enough to be acted on; one was written into a source comment as established fact.

A causal story that explains the symptom is the *default output* of a language model. It is not
evidence. This is why the gate is REPRODUCE-RED, not "does the chain make sense".

---

## Anti-patterns: forbidden cause statements

| Forbidden | Why it's seductive | Recorded-state alternative |
|---|---|---|
| "The symptom *suggests* X" | X explains everything observed | Replay the exact bytes through the real path; reproduce RED |
| "The agent said it couldn't find the file" | first-person, sounds authoritative | Pull the **tool's** output from the DB/log, not the actor's account of it |
| "It's flaky / timing / variance" | unfalsifiable from a summary | Run N times; if failures rotate, enumerate **distinct** defects |
| "It's environmental" | ends the investigation | Name the env delta and prove it by asymmetry (platform/env/1st-vs-2nd run) |
| "The fix failed — I ran it and it still broke" | you *saw* it break | Hash/HEAD-verify the substrate before believing any verdict from it |
| "The model is just bad at this" | models are imperfect | Framework fault first; blame the model only on damning recorded evidence |
| "Nothing in the codebase does X" | exhaustive-sounding | A universal claim needs exhaustive proof or an adversarial refuter |

---

## Counter-example 1 — the perfect 5 Whys chain that was entirely wrong

**Claimed cause.** A config file was silently overwritten with defaults.

> Config wiped → *why?* defaults were written over it → *why?* a writer marshaled a default config
> → *why?* the loader returned defaults → *why?* it treats a missing file as first-run → *why?* it
> can't distinguish first-run from a bad path.

Six levels deep, terminating on a real, fixable design flaw in `LoadConfigFromFile`. It was
believed so completely that the causation was written into a code comment:
*"That is not theoretical — it destroyed 11KB and 42 sections of a live config on 2026-07-16."*

**What refuted it.** One grep. **Every config writer in the tree loads and writes the *same* path** —
where a missing file means *create*, not *destroy*. The shape the chain requires (load path A, write
path B) **does not exist in the codebase.**

**The real cause** (found later, from recorded state) appears **nowhere in that chain** and could not
have been reached by asking "why?" again.

**Rule this teaches.** 5 Whys is a *chaining* method for use once you are standing on reproduced
recorded state. As a discovery tool it is a confabulation engine: it will always terminate on
something plausible, because each step is generated to justify the step above.

---

## Counter-example 2 — "I ran it and watched it fail" (verify your verifier)

**Claimed cause.** "The fix FAILED." The fix was deployed to a Windows box, the destroying command
was run, and the config was destroyed again — 21318 → 9482 bytes. Observed directly, twice more.

**What refuted it.** The test target was **stale**. `scp` had silently failed on files locked by a
running `go test` (exit 0, file unchanged). The box was executing *old code*. The tell was in the
investigator's own output and was read past:

```
--- FAIL: TestLoadConfigFromFile_NonexistentReturnsDefaults
```

That test name **had been deleted**. A deleted test cannot run. The substrate was lying and the
output said so.

After a `git fetch` + hash-verified HEAD, the same command on the same box: config **byte-identical**,
across two uncached runs.

**Cost.** Three additional destructions of live operator data, chasing a verdict from code that was
never on the machine.

**Rule this teaches.** Never trust a result from a substrate you have not hash/HEAD-verified. "It's
deployed" is a hypothesis. `scp`-and-hope is not a transport. And when output contains something
impossible, stop — that is the substrate telling you it isn't what you think.

---

## Counter-example 3 — diagnosing from the actor's narration

**Claimed cause.** "A permission denial is being reported as *file not found*. Something upstream is
swallowing the resolver's accurate error and substituting a not-found. That's a fail-loud violation
and it cost a whole run."

Specific, mechanistic, names a real anti-pattern. Believed because the agent reported:

> *"the document file does not exist in the workspace directory at C:\Users\...\workspace"*

...while the file demonstrably existed elsewhere.

**What refuted it.** The **tool's actual output**, pulled from `tool_calls` in the DB:

```
14:32:17  browser_set_file_input | Cannot attach "C:\...\Downloads\document - ....pdf": it is outside the
          allowed path sandbox (absolute paths must be in allowed_paths list).
14:32:22  browser_set_file_input | Browser action failed: file input path not accessible:
          "C:\...\.roboticus\workspace\document - ....pdf": GetFileAttributesEx...
```

The framework was **exactly right**. It named the sandbox and the remedy. The *agent*, having been
correctly denied, **invented a workspace path**, retried, and got a genuine not-found — then
narrated that second failure as the problem. The investigator believed the actor's story instead of
reading the two rows above it.

**Rule this teaches.** An agent's (or a human's) account of an error is **tier-3 evidence**. The
tool's recorded output is tier-1. When they disagree, the actor is wrong. Rank evidence explicitly:
*exact bytes > rendered summary > narration > plausibility*, and forbid the bottom two as cause.

---

## Counter-example 4 — the substrate mangled the input (not the system under test)

**Claimed cause.** "`config set` cannot set array values — a real CLI/agent tool-parity gap." It
failed loudly and specifically, which made it credible:

```
Error: invalid config: toml: cannot decode TOML string into struct field
       core.SecurityConfig.AllowedPaths of type []string
```

**What refuted it.** One controlled test in a clean environment:

```
$ config set security.allowed_paths '["/tmp/one","/tmp/two"]'
Set security.allowed_paths = ["/tmp/one","/tmp/two"]
→ allowed_paths = ['/tmp/one', '/tmp/two']
```

It works. `parseTOMLLiteral` already TOML-parses arrays. **PowerShell had stripped the quotes** when
passing the argument to the native binary, so the value arrived as a bare string — hence "cannot
decode TOML **string**". The error message was accurate; it was describing the *shell's* mangling.

**Rule this teaches.** A real error message from a real system is still not a cause. Before blaming
the system under test, prove the input reached it intact. Corollary to *verify your verifier*: verify
your **harness** — shells, quoting, encodings, and transports are part of the substrate.

---

## Counter-example 5 — the unfalsifiable universal (refuted by an adversary, not the author)

**Claimed cause.** Investigating why an agent fabricated success: *"Every truthfulness guard checks
'claim without tools'. **Nothing anywhere** compares a claim against the CONTENT of the tool results
it contradicts."*

Backed by real reading of six guard files, and by a measured, controlled experiment (which held up).
The investigator had genuinely looked.

**What refuted it.** A **separate adversarial reviewer**, instructed to refute rather than confirm,
found in one pass:

```
guards_financial_verification.go:21-98  ActionVerificationGuard.CheckWithContext
  → iterates ctx.ToolResults, calls toolResultSignalsFailure(tr),
    rejects with "claimed financial success but tool reported failure"
```

Exactly the mechanism claimed not to exist. The universal ("nothing anywhere") was **false**. The
narrower claim survived — that guard is allowlisted to financial tools and never sees browser tools —
but the framing was wrong, and the wrong framing pointed at the wrong fix (*build* the mechanism)
instead of the right one (*widen* the mechanism that already exists).

**Rule this teaches.** Universal negatives ("nothing does X", "there is no Y") require exhaustive
proof or an adversarial refuter. They are the highest-risk claim shape because they are unfalsifiable
by the person making them — you cannot grep for what you didn't think to name. Adversarial refutation
must be a **distinct** reviewer defaulting to "refuted"; homogeneous confirmers agree on wrong answers.

---

## The one that held — what "done" looks like

**Observed failure.** Running `go test ./internal/core/` on a Windows box destroyed the operator's
live 21KB config (110 sections → 68, primary model reverted to a cloud default).

**Recorded bytes pulled** (not narration, not inference):
- Daemon log records a changed-field list per config write. The wipe: `14:18:58`, `fields=["agent",
  "models","providers","memory","channels","security","cors","browser","tool_search",
  "disabled_bundled_providers"]` — all ten sections at once.
- Session transcript: `go test ./internal/core/` launched at `14:18:36`. **22 seconds before.**
- Audit record `identity['config_patch:latest']` held only an unrelated model switch ⇒ the writer
  **bypassed the audited path** ⇒ tests (which pass a nil store).
- `tool_calls`: 11 calls in the window, all browser/read_file, last at `12:13:53` ⇒ the agent was
  idle 5 minutes before the wipe. **Exonerated by recorded state, not by argument.**

**Reproduced RED** — non-destructively, on the real box:
```
HOME             = C:\Users\...\Temp\TestProbe...\001
ConfigFilePath() → C:\Users\jonat\.roboticus\roboticus.toml
NOT ISOLATED
```

**Root cause.** `homeDir()` reads `USERPROFILE` **first** on Windows and returns; the test isolation
idiom `t.Setenv("HOME", t.TempDir())` is therefore a **silent no-op** there, and `ConfigFilePath()`
resolves to the real user config.

**Falsifiable claim attached.** *"Redirect home; if `ConfigFilePath()` does not move, isolation is
inert."* An offline test on any OS.

**Why it hid.** Differential/asymmetry analysis: `HOME` works on macOS/Linux; a fresh Windows CI
runner has **no config to destroy**, so tests create one and pass green. Failure was invisible in
every lane that ran.

**Systemic fix** (chokepoint, not trigger): one platform-agnostic override consulted first in the one
function that maps "home" onto this platform's variable; one redirect helper; an AST fitness test
failing any test that sets `HOME`/`USERPROFILE` by hand (walks the **whole repo** — a guard that names
its own subtrees has holes); and a write-time guard that **panics** if a test targets the real user's
directory (because 7 test files never isolated at all — invisible to an isolation-idiom fix).

**Blind instrumentation repaired as part of the RCA**: the audit record was a single
`ON CONFLICT DO UPDATE` key, so each patch destroyed the previous one — logged as a finding.

**GREEN, confirmed on repeat**: HEAD hash-verified identical local vs remote **first**; then the
destroying command run uncached ×2 — `roboticus.toml`, `keystore.enc`, `roboticus.db` all
**byte-identical** before/after.

**The contrast that matters.** This RCA and Counter-example 1 were performed by the same investigator,
on the same defect, hours apart. The difference is not intelligence or effort — it is that this one
started at the recorded state and the other started at a hypothesis.

---

## Checklist (fail any → the RCA is not done)

- [ ] Exact observed failure quoted (error string / wrong value / failing assertion) — not a paraphrase
- [ ] Ground-truth location named; if not recorded ⇒ **instrumentation is the first deliverable**
- [ ] Cause **reproduced RED** by replaying real bytes through the real code path
- [ ] **Falsifiable claim** attached — ideally an offline test — "this check, if it passes, proves me wrong"
- [ ] Substrate hash/HEAD-verified (right commit, right env, inputs arrived intact)
- [ ] Multiple distinct defects enumerated, not collapsed into "flaky"
- [ ] An **adversary** tried to refute it and failed (mandatory for universal negatives)
- [ ] Controls where a measurement is claimed (positive **and** negative)
- [ ] Fix targets the **chokepoint**; blind diagnostics repaired in the same change
- [ ] GREEN proven on **repeated** runs, not one pass
