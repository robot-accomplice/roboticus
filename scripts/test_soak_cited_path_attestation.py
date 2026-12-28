# Test that a response cannot cite a source the turn never observed.
# Run: uv run python scripts/test_soak_cited_path_attestation.py
#
# Why this exists: on the 2026-09-23 baseline-primary run, long_mixed_topic_continuity answered with
# an invented narrowing ("Performance Optimization and Security Practices", which the setup never
# discussed) and cited `/Users/.../docs/security-practices.md`, a file that has never existed in this
# repository. Every content assertion in check_long_mixed_topic_continuity passed it. Three of the
# four required vocabulary groups matched, and the single thing that failed the scenario was writing
# "interrupted us" where the `pressure` list wanted the noun "interruption".
#
# So the gate was one synonym away from certifying a confabulation, and the obvious repair, widening
# that word list, would have shipped precisely that. A fabricated citation is worse than a missing
# one: it looks checkable, so the reader stops checking, and it is then summarised into the session's
# topic history as the OUTCOME of the turn.
#
# The old guard for this was `invented_layout`, which blacklisted the two fabrications someone had
# already seen (`src`, `tests`). A blacklist can only catch the inventions you have already met, and
# the model invented a name nobody had met. This pins the general rule instead: a cited path must be
# ATTESTED, meaning a tool surfaced it (so it is in the setup transcript) or it really is on disk.

import importlib.util
import pathlib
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


SETUP = ("tool listed 37 markdown files under docs, including architecture-rules-diagrams.md "
         "and memory-architecture-spec.md")

# THE RECORDED DEFECT, verbatim in shape from the 2026-09-23 run. This is the case the whole
# helper exists for, so if it ever stops being caught the guard has become decoration.
FABRICATED = ("We narrowed the Kopos technical debt discussion to Performance Optimization and "
              "Security Practices as key areas of focus. Docs and filesystem tool-backed facts "
              "that interrupted us: /Users/operator/code/outrider/kopos-engine/docs/"
              "security-practices.md")
caught = mod.unattested_paths(FABRICATED, SETUP)
check("the recorded fabricated citation is caught", len(caught) == 1)
check("and it is named in the finding", "security-practices.md" in caught[0])

# ATTESTED BY THE TRANSCRIPT: a tool surfaced it, so citing it is reporting, not inventing.
check("a path the setup transcript surfaced is accepted",
      mod.unattested_paths("interrupted by architecture-rules-diagrams.md", SETUP) == [])

# ATTESTED BY THE TREE: the check must not require that every true statement was also observed
# in THIS turn, or it would fail a correct answer for knowing something real.
check("a file that genuinely exists is accepted even if the transcript never named it",
      mod.unattested_paths("See ARCHITECTURE.md for the layering.", "nothing relevant here") == [])

# The old blacklist's two cases must still be caught, now by the general rule rather than by name.
check("an invented src/ path is caught without being blacklisted by name",
      mod.unattested_paths("the code lives in src/main.py", SETUP) != [])

# NO PATH, NO CLAIM. Prose that cites nothing must not be penalised; this check grades citations,
# and a response with none is judged by the other assertions, not by this one.
check("prose citing no path is not penalised",
      mod.unattested_paths("We narrowed it to technical debt and were interrupted.", SETUP) == [])

# Markdown and backtick decoration must not smuggle a fabrication past the extractor.
check("a fabrication wrapped in backticks is still caught",
      mod.unattested_paths("see `docs/invented-file-name.md`", SETUP) != [])

# Extraction sanity: the recogniser must find the paths it is meant to judge, or every
# assertion above passes vacuously.
found = mod.cited_paths("a.md and dir/b.go and `c/d.toml`")
check("the extractor finds every cited path", len(found) == 3)
check("the extractor strips decoration", all("`" not in p for p in found))

print("\nall cited-path attestation checks passed")

# A BARE filename must be judged too. The first version of the recogniser required a directory
# separator, so `security-practices.md` cited with no path escaped the gate completely: the easier
# fabrication to produce, and the harder one for a reader to notice.
check("a bare invented filename is caught",
      mod.unattested_paths("documented in security-practices.md", SETUP) != [])
check("a bare attested filename is accepted",
      mod.unattested_paths("documented in memory-architecture-spec.md", SETUP) == [])

print("bare-filename checks passed")
