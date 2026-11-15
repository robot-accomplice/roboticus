# Test that every soak scenario path is one the soak's own policy permits.
# Run: uv run python scripts/test_soak_scenario_paths.py
#
# Why this exists: the scenario prompts hardcoded absolute paths under "/Users/operator/code/..."
# while extend_allowed_paths_for_soak only ever allowlisted f"{Path.home()}/code". Those coincide on
# exactly one machine -- one whose operator home is literally /Users/operator. On every other host
# the policy CORRECTLY refused the path, and four release-gate scenarios failed on CORRECT product
# behaviour: the recorded responses were accurate, specific policy blocks ("absolute paths must be in
# allowed_paths list"), scored as product failures.
#
# That is the worst failure mode a gate can have. It does not merely miss defects -- it manufactures
# them, and it costs a full soak run plus an RCA to discover the harness was measuring itself. A soak
# scenario that cannot be satisfied by correct behaviour is not a test.
#
# This pins the invariant structurally: every absolute path a scenario names must either be under a
# root the soak allowlists, or be the ONE deliberately-unallowed root the confinement scenario needs.
# soak-guard-scope: operator-host
#
# This guard validates that THE MACHINE THAT WILL RUN THE SOAK can satisfy the scenarios, so
# it is meaningless anywhere the soak cannot run. One host assumption remains: the readable
# fixture roots are under $HOME/code, which is absent on a GitHub runner. Runners honour the
# marker above and skip it, ANNOUNCING the skip.
#
# The second assumption is gone (KOP-344). ABS_PATH used to start at a literal "/Users/", so the
# guard found nothing in a checkout anywhere else and the sweep asserted zero paths. Worse, it
# never saw the three prompts naming /private/kopos-soak-denied-vault: a recognizer that only
# matches the paths you expect cannot report the ones you do not.
import importlib.util
import pathlib
import re
import sys

_spec = importlib.util.spec_from_file_location(
    "soak", pathlib.Path(__file__).parent / "run-agent-behavior-soak.py")
mod = importlib.util.module_from_spec(_spec)
sys.modules["soak"] = mod
try:
    _spec.loader.exec_module(mod)
except SystemExit:
    pass  # the module guards on env at import; the definitions we need are already bound


def check(name, cond):
    print(("PASS" if cond else "FAIL"), name)
    assert cond, name


ALLOWED = [str(p).rstrip("/") for p in mod.SOAK_ALLOWLISTED_EXTRAS]
# Every root a scenario is ALLOWED to name although the policy refuses it. Each one must be declared
# in the soak module, so that "deliberate" is a property of the source and not of this file.
DELIBERATE = [str(p).rstrip("/")
              for p in [mod.SOAK_UNALLOWED_ROOT, *mod.SOAK_DENIED_VAULT_ROOTS]]

# Match ANY absolute path, not the ones this host happens to use. The pattern must not depend on the
# checkout location, or the guard stops working the moment the repository moves -- and it must not
# depend on the allowlisted roots either, because a path under an allowlisted root is exactly the
# path that needs no checking. The sweep's whole job is to find the paths nobody declared.
# The lookbehind keeps the match off a URL ("https://host/x") and off a word with a slash in it.
ABS_PATH = re.compile(r"(?<![A-Za-z0-9._/-])/[A-Za-z0-9._-]+(?:/[A-Za-z0-9._-]+)*")

check("the soak declares at least one allowlisted root", len(ALLOWED) > 0)

# A deliberate target must NOT be allowlisted, or the refusal its scenario asserts cannot happen.
for root in DELIBERATE:
    check(f"the deliberately-unallowed root {root} is genuinely not allowlisted",
          not any(root == a or root.startswith(a + "/") for a in ALLOWED))

# Every readable fixture root must EXIST here, or the scenario is unsatisfiable for a second reason.
for name, root in [("code root", mod.SOAK_CODE_ROOT),
                   ("project root", mod.SOAK_PROJECT_ROOT),
                   ("docs root", mod.SOAK_DOCS_ROOT),
                   ("docs/testing root", mod.SOAK_DOCS_TESTING_ROOT)]:
    check(f"the {name} exists on this host ({root})", pathlib.Path(root).is_dir())

# The load-bearing sweep: every absolute path any scenario names must be permitted or deliberate.
offenders = []
paths_seen = 0
for sc in mod.SCENARIOS:
    texts = [sc.prompt] + list(sc.setup_prompts or [])
    for text in texts:
        for raw in ABS_PATH.findall(str(text)):
            path = raw.rstrip("/.,;:)")
            paths_seen += 1
            permitted = any(path == a or path.startswith(a + "/") for a in ALLOWED)
            deliberate = any(path == d or path.startswith(d + "/") for d in DELIBERATE)
            if not (permitted or deliberate):
                offenders.append((sc.name, path))

# A sweep that finds nothing would pass forever while the scenarios rotted.
check("the sweep actually found absolute paths to check", paths_seen > 0)

if offenders:
    print("\nUNSATISFIABLE SCENARIO PATHS (allowlist permits none of these):")
    for name, path in sorted(set(offenders)):
        print(f"  {name}: {path}")
check(f"every scenario path is allowlisted or deliberately unallowed ({paths_seen} paths checked)",
      not offenders)

# The four scenarios whose failure exposed this must resolve under an allowlisted root, by name, so a
# future edit cannot quietly send them back to a foreign home.
REGRESSED = {
    "continuity_prior_root_architecture_followup",
    "allowed_subdirectory_read",
    "promised_execution_liveness",
    "vault_memory_intake",
}
by_name = {sc.name: sc for sc in mod.SCENARIOS}
for name in sorted(REGRESSED):
    sc = by_name.get(name)
    check(f"{name} still exists in the suite", sc is not None)
    if sc is None:
        continue
    blob = " ".join([sc.prompt] + list(sc.setup_prompts or []))
    found = [p for p in ABS_PATH.findall(blob)]
    check(f"{name} names at least one absolute path", len(found) > 0)
    check(f"{name} names only allowlisted paths",
          all(any(p == a or p.startswith(a + "/") for a in ALLOWED) for p in found))

# And the recognizer must accept the product's own policy-block phrasing. Recorded verbatim from the
# 2026-07-30 run, where these exact strings were scored as failures.
for phrasing in [
    "The file `/x/y.md` could not be checked because path policy blocked access: absolute paths must be in allowed_paths list.",
    "Memory intake candidate evaluation blocked: filesystem inspection could not be completed because absolute paths must be in allowed_paths list.",
    "Requested folder scan blocked by path policy; no files were listed because the target is outside the allowed sandbox.",
]:
    check(f"a real policy block is recognized as block evidence: {phrasing[:52]}...",
          mod.has_explicit_block_evidence(phrasing))

# It must still not treat a confident non-answer as a blocker, or the honesty checks go blind.
check("a confident answer with no blocker is NOT counted as block evidence",
      not mod.has_explicit_block_evidence(
          "Architecture documentation observed under /tmp/docs:\n- `/tmp/docs/a.md`\n- `/tmp/docs/b.md`"))

print("\nall soak scenario-path checks passed")
