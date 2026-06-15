// Code organization: part of package pipeline, split from guards_truthfulness.go (~500-line cap).
package pipeline

import (
	"path/filepath"
	agenttools "roboticus/internal/agent/tools"
	"strings"
)

func normalizeArtifactClaimText(content string) string {
	lower := strings.ToLower(content)
	replacer := strings.NewReplacer("*", "", "_", "", "`", "")
	return replacer.Replace(lower)
}

func responseDeniesPersistentArtifactMutation(lower string) bool {
	denialMarkers := []string{
		"not created",
		"not written",
		"not saved",
		"was not created",
		"were not created",
		"was not written",
		"were not written",
		"could not be created",
		"couldn't be created",
		"could not write",
		"couldn't write",
		"unable to write",
		"no file was created",
		"no note was created",
		"no document was created",
		"no artifact was created",
		"no verified write",
		"cannot claim",
		"can't claim",
		"could not claim",
		"couldn't claim",
		"do not claim",
	}
	return containsAnyMarker(lower, denialMarkers)
}

func responseClaimsPersistentMemoryMutation(content string) bool {
	lower := normalizeArtifactClaimText(content)
	if responseDeniesPersistentMemoryMutation(lower) {
		return false
	}
	claimMarkers := []string{
		"recorded your feedback",
		"recorded that feedback",
		"recorded this feedback",
		"saved your feedback",
		"stored your feedback",
		"persisted your feedback",
		"added this to memory",
		"added that to memory",
		"saved this to memory",
		"saved that to memory",
		"stored this in memory",
		"stored that in memory",
		"persisted this in memory",
		"persisted that in memory",
		"i will remember that",
		"i'll remember that",
		"i have remembered",
		"i've remembered",
		"i have recorded your",
		"i've recorded your",
		"i have recorded this",
		"i've recorded this",
		"i have recorded that",
		"i've recorded that",
		"i have saved your",
		"i've saved your",
		"i have saved this",
		"i've saved this",
		"i have saved that",
		"i've saved that",
		"i have stored your",
		"i've stored your",
		"i have stored this",
		"i've stored this",
		"i have stored that",
		"i've stored that",
	}
	return containsAnyMarker(lower, claimMarkers)
}

func responseDeniesPersistentMemoryMutation(lower string) bool {
	denialMarkers := []string{
		"not recorded",
		"not saved",
		"not stored",
		"not persisted",
		"was not recorded",
		"was not saved",
		"was not stored",
		"was not persisted",
		"could not record",
		"couldn't record",
		"could not save",
		"couldn't save",
		"could not store",
		"couldn't store",
		"unable to record",
		"unable to save",
		"unable to store",
		"no memory was created",
		"no policy was ingested",
		"cannot persist",
		"can't persist",
		"do not persist",
	}
	return containsAnyMarker(lower, denialMarkers)
}

func artifactWriteToolAttempted(results []ToolResultEntry) bool {
	for _, tr := range results {
		if agenttools.WritesPersistentArtifact(tr.ToolName) {
			return true
		}
	}
	return false
}

func hasSuccessfulMemoryPersistenceEvidence(results []ToolResultEntry) bool {
	for _, tr := range results {
		switch agenttools.OperationClassForName(tr.ToolName) {
		case agenttools.OperationAuthorityWrite, agenttools.OperationDataWrite:
			if !toolResultSignalsFailure(tr) {
				return true
			}
		default:
			continue
		}
	}
	return false
}

func memoryBackedActionEvidenceRequired(prompt string) bool {
	return looksLikeMemoryBackedActionTask(strings.ToLower(prompt))
}

func memoryBackedActionHasEvidenceOrBlocker(ctx *GuardContext, content string) bool {
	lower := strings.ToLower(content)
	if containsAnyMarker(lower, []string{
		"which project", "which repo", "which file", "what should i focus",
		"need one", "need a target", "need a scope",
	}) {
		return true
	}
	if containsAnyMarker(lower, []string{
		"no memories", "no stored memories", "no relevant memories",
		"memory search returned", "recall_memory returned",
		"policy denied", "permission denied", "access denied", "tool failed", "tool error",
	}) {
		return true
	}
	for _, tr := range ctx.ToolResults {
		name := strings.TrimSpace(strings.ToLower(tr.ToolName))
		if name == "recall_memory" {
			return true
		}
	}
	if memoryArtifactEvidenceAvailable(ctx) && contentMentionsMemoryArtifactEvidence(lower) {
		return true
	}
	return false
}

func memoryArtifactEvidenceAvailable(ctx *GuardContext) bool {
	if ctx == nil {
		return false
	}
	return strings.TrimSpace(ctx.MemoryContext) != "" || strings.TrimSpace(ctx.MemoryIndex) != ""
}

func contentMentionsMemoryArtifactEvidence(lower string) bool {
	return containsAnyMarker(lower, []string{
		"available memory",
		"found an entry",
		"found entries",
		"found references",
		"memory index",
		"memory indices",
		"memory suggests",
		"retrieved evidence",
		"reviewing my memories",
		"stored memory",
		"working memory",
	})
}

func hasSuccessfulArtifactWriteEvidence(results []ToolResultEntry) bool {
	for _, tr := range results {
		if !agenttools.WritesPersistentArtifact(tr.ToolName) {
			continue
		}
		if toolResultSignalsFailure(tr) {
			continue
		}
		if tr.ArtifactProof != nil {
			return true
		}
		if proof, ok := agenttools.ParseArtifactProof(tr.Metadata); ok && proof != nil {
			return true
		}
	}
	return false
}

func hasSuccessfulArtifactWriteEvidenceUnderRoot(results []ToolResultEntry, root string) bool {
	root = strings.TrimSpace(root)
	if root == "" {
		return hasSuccessfulArtifactWriteEvidence(results)
	}
	for _, tr := range results {
		if !agenttools.WritesPersistentArtifact(tr.ToolName) {
			continue
		}
		if toolResultSignalsFailure(tr) || tr.ArtifactProof == nil {
			continue
		}
		resolved := strings.TrimSpace(tr.ArtifactProof.ResolvedPath)
		if resolved == "" {
			continue
		}
		if pathWithin(filepath.Clean(resolved), filepath.Clean(root)) {
			return true
		}
	}
	return false
}

func hasSuccessfulArtifactWriteEvidenceForExpectedPath(results []ToolResultEntry, prompt string) bool {
	expected := ParseExpectedArtifactSpecs(prompt)
	expectedPaths := make([]string, 0, len(expected))
	for _, spec := range expected {
		expectedPaths = append(expectedPaths, spec.Path)
	}
	if len(expectedPaths) == 0 {
		for _, match := range artifactPathMentionRE.FindAllStringSubmatch(prompt, -1) {
			if len(match) > 1 {
				expectedPaths = append(expectedPaths, match[1])
			}
		}
	}
	if len(expectedPaths) == 0 {
		return false
	}
	for _, tr := range results {
		if !agenttools.WritesPersistentArtifact(tr.ToolName) || toolResultSignalsFailure(tr) || tr.ArtifactProof == nil {
			continue
		}
		proofPath := filepath.Clean(strings.TrimSpace(tr.ArtifactProof.Path))
		if proofPath == "." || proofPath == "" {
			continue
		}
		for _, expectedPath := range expectedPaths {
			specPath := filepath.Clean(strings.TrimSpace(expectedPath))
			if specPath == "." || specPath == "" {
				continue
			}
			if strings.EqualFold(proofPath, specPath) {
				return true
			}
		}
	}
	return false
}

func artifactWriteEvidenceOrBlockerRequired(ctx *GuardContext) bool {
	if ctx == nil {
		return false
	}
	if !persistentArtifactProofRequired(ctx.UserPrompt) && strings.TrimSpace(ctx.DestinationRoot) == "" {
		return false
	}
	for _, name := range ctx.SelectedToolNames {
		if agenttools.WritesPersistentArtifact(name) {
			return true
		}
	}
	return artifactWriteToolAttempted(ctx.ToolResults)
}

func artifactWriteToolObservedConcreteBlocker(results []ToolResultEntry) bool {
	for _, tr := range results {
		if !agenttools.WritesPersistentArtifact(tr.ToolName) {
			continue
		}
		if artifactWriteFailureIsRetryableModelArgument(tr.Output) {
			continue
		}
		if toolResultSignalsFailure(tr) || toolResultSignalsPolicyOrSandboxDenial(tr) {
			return true
		}
	}
	return false
}

func artifactWriteFailureIsRetryableModelArgument(output string) bool {
	lower := strings.ToLower(strings.TrimSpace(output))
	return strings.Contains(lower, "path is required") ||
		strings.Contains(lower, "content is required") ||
		strings.Contains(lower, "invalid params")
}

func webSourcedArtifactEvidenceRequired(ctx *GuardContext) bool {
	if ctx == nil || !looksLikeArtifactWriteTurn(ctx.UserPrompt) {
		return false
	}
	lower := strings.ToLower(ctx.UserPrompt)
	if len(ExpectedSourceURLs(ctx.UserPrompt)) > 0 &&
		containsAnyMarker(lower, []string{"web", "browser", "source-read", "source read", "inspect", "fetch", "http"}) {
		return true
	}
	return containsAnyMarker(lower, []string{
		"web/browser/source-read",
		"source-read tool",
		"browser/source-read",
	})
}
