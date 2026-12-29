// Package pathroots holds the filesystem roots that a pipeline turn resolves paths against.
// The pipeline keeps one Roots value. It copies Workspace and AllowedPaths to each session
// for the tool sandbox, and the resolvers read all four roots.
package pathroots

// Roots is the set of filesystem roots for one pipeline.
type Roots struct {
	Workspace     string   // agent workspace root, propagated to sessions for the tool sandbox
	CurrentRoot   string   // current repository or process working directory for source-backed code turns
	AllowedPaths  []string // extra paths outside the workspace that tools may access
	ObsidianVault string   // configured Obsidian vault root for authoring destination resolution
}
