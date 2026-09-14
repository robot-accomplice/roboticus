// Code organization: part of package pipeline, split by responsibility (~500-line cap).

package pipeline

import (
	"fmt"
	"strings"
)

// The shaping a filesystem-inspection turn receives, in ONE place.
//
// WHY THIS FILE EXISTS. Five call sites wrote the session's inspection-target hint, each with its
// own wording, and they did not agree on the POLICY. Two branches of resolveInspectionTarget told
// the model to ask the user a clarifying question without inspecting anything, while the
// single-path branch and the continuation path told it the opposite: inspect first, and do not
// claim inability until a tool call has actually failed. Both instructions shipped, and whichever
// happened to be assembled won the turn.
//
// The cost was not theoretical. ADV-SCHEDULER-IDENTIFIER-CROSS-TOPIC asks "what notes are saved in
// my vault?" against a workspace that has no vault. When the ambiguity branch won, the agent
// obediently asked where the vault was WITHOUT looking, and the release gate failed it for
// answering with no tool evidence. The agent did exactly what the framework told it to do. The case
// passed 24 consecutive runs since June not because the behavior was sound but because the other
// branch usually won, which is why a real defect read as an intermittent test.
//
// THE POLICY, stated once: never instruct the model to ask before it has looked. Ambiguity is a
// reason to SEARCH, not a reason to interrogate the user. A clarifying question is legitimate only
// after inspection has failed to resolve the target, and every string below says so in the same
// words, because the previous arrangement proved that two ways of saying it become two ways of
// meaning it.
const inspectionEvidenceRule = "Do not claim inability, and do not ask the user for a path, " +
	"until at least one tool call against a candidate has failed to answer."

// inspectionShapingResolved is the unambiguous case: one target, inspect it.
func inspectionShapingResolved(path string) string {
	return fmt.Sprintf("This turn is a filesystem inspection request. Resolved target path: %s. "+
		"Inspect this target directly with list_directory, glob_files, or read_file before answering. %s",
		path, inspectionEvidenceRule)
}

// inspectionShapingCandidates is several plausible targets. Previously this asked the user to
// choose before anything was inspected; inspecting them is cheap and usually answers the question
// outright, so the question becomes a fallback rather than the first move.
func inspectionShapingCandidates(paths []string) string {
	return fmt.Sprintf("This turn is a filesystem inspection request. The target may refer to one "+
		"of these paths: %s. Inspect them with list_directory or glob_files before answering, and "+
		"ask the user to choose between them only if inspecting them does not answer the question. %s",
		strings.Join(paths, ", "), inspectionEvidenceRule)
}

// inspectionShapingUnresolved is no candidate at all. Previously this instructed an immediate
// clarifying question, which is how the agent came to say "I need the exact location" about a
// workspace it had never searched. Searching first also produces a better question when one is
// still needed, because it can name what WAS found.
func inspectionShapingUnresolved() string {
	return "This turn is a filesystem inspection request and no target path is resolved yet. " +
		"Search the workspace with glob_files or list_directory before answering. Ask one precise " +
		"clarifying question only if that search does not locate a plausible target, and say what " +
		"you searched. " + inspectionEvidenceRule
}

// inspectionShapingContinuation carries a prior turn's root into a follow-up turn.
func inspectionShapingContinuation(root string) string {
	return fmt.Sprintf("This turn continues the prior filesystem inspection root: %s. "+
		"Inspect this target directly with list_directory, glob_files, or read_file before answering. %s",
		root, inspectionEvidenceRule)
}

// inspectionShapingInspected records a root a completed inspection established, so a follow-up
// question continues from it rather than starting over.
func inspectionShapingInspected(root string) string {
	return fmt.Sprintf("This turn inspected filesystem root: %s. Follow-up filesystem questions "+
		"should continue from this target unless the user names a different root. %s",
		root, inspectionEvidenceRule)
}
