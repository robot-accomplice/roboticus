// Code organization: part of package tools, split by responsibility (~500-line cap).

package tools

// Directory names a recursive walk must not descend into, in ONE place.
//
// WHY THIS FILE EXISTS. Four walkers over user trees each carried their own private list and no
// two agreed: glob_files pruned eight names, the filesystem-count and architecture-inspection
// direct stages pruned three, and the project inventory pruned nine DIFFERENT ones and forgot
// .git. They disagreed on membership and on policy, so the same tree measured differently
// depending on which code path asked.
//
// That was not merely untidy, it was measurably expensive. glob_files(**/*.md) over ~/code took
// 51,455ms against 256ms for the same pattern scoped to one repository, which is what drove the
// prune list in the first place -- and the fix landed on ONE of the four walkers. The
// filesystem-count stage kept descending into every .venv and __pycache__ in the tree and spent
// ~20 SECONDS of framework time answering "how many markdown files", 100% of that turn, recorded
// in two consecutive soak runs (22.14s at 3dac2423, 19.05s at ae955e63).
//
// TWO TIERS, because "skip this" has two different justifications and collapsing them is how the
// lists drifted apart in the first place:
//
//   - GENERATED: regenerable machine output and VCS internals. Nothing a human wrote lives here,
//     so no walk can lose a user's file by skipping it. Safe for EVERY walker, including a
//     general-purpose search tool.
//   - NON-AUTHORED: third-party source and build output. Real files that a user might genuinely
//     want to search, but not THIS project's authored content. Only for walkers answering "what
//     is in my project", never for a search tool, because a glob that silently misses a real
//     match is a worse failure than a slow one.
//
// A caller picks the tier that matches its question. Adding a name is a decision about which
// justification it satisfies, made once, here.

// generatedTreeDirs is tier one: regenerable, never authored.
var generatedTreeDirs = map[string]bool{
	".git":          true,
	"node_modules":  true,
	"__pycache__":   true,
	".venv":         true,
	".mypy_cache":   true,
	".pytest_cache": true,
	".ruff_cache":   true,
	".gradle":       true,
}

// nonAuthoredTreeDirs is tier two: real content, but not this project's own.
//
// vendor sits here rather than in tier one on purpose: vendored dependencies are committed
// third-party SOURCE, not machine output, and a user searching for a symbol may legitimately want
// to find it there. It is excluded only when the question is "what did I write".
var nonAuthoredTreeDirs = map[string]bool{
	"vendor":   true,
	"dist":     true,
	"build":    true,
	"target":   true,
	"out":      true,
	"coverage": true,
	".next":    true,
	"tmp":      true,
}

// PruneGeneratedDir reports whether a walk must skip name because it holds no authored file.
// Use this for general-purpose search: it can never hide something a user wrote.
func PruneGeneratedDir(name string) bool {
	return generatedTreeDirs[name]
}

// PruneNonAuthoredDir reports whether a walk answering "what is in MY project" must skip name.
// Superset of PruneGeneratedDir: also excludes third-party source and build output.
func PruneNonAuthoredDir(name string) bool {
	return generatedTreeDirs[name] || nonAuthoredTreeDirs[name]
}
