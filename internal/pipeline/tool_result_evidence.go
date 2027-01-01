package pipeline

import (
	"strings"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/pipeline/guards"
)

func currentTurnToolResults(sess *Session) []guards.ToolResultEntry {
	if sess == nil {
		return nil
	}
	msgs := sess.Messages()
	lastUserIdx := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			lastUserIdx = i
			break
		}
	}
	if lastUserIdx < 0 {
		return nil
	}
	var results []guards.ToolResultEntry
	for i := lastUserIdx + 1; i < len(msgs); i++ {
		if msgs[i].Role != "tool" {
			continue
		}
		entry := guards.ToolResultEntry{
			ToolName:   msgs[i].Name,
			Output:     msgs[i].Content,
			CallFailed: msgs[i].ToolFailed,
			Status:     msgs[i].ToolStatus,
			Metadata:   msgs[i].Metadata,
		}
		if proof, ok := agenttools.ParseArtifactProof(msgs[i].Metadata); ok {
			entry.ArtifactProof = proof
		}
		if proof, ok := agenttools.ParseArtifactReadProof(msgs[i].Metadata); ok {
			entry.ReadProof = proof
		}
		if proof, ok := agenttools.ParseInspectionProof(msgs[i].Metadata); ok {
			entry.Inspection = proof
		}
		results = append(results, entry)
	}
	return results
}

func toolResultEvidenceItems(results []guards.ToolResultEntry) []string {
	var items []string
	for _, tr := range results {
		if tr.ArtifactProof == nil {
			if tr.ReadProof == nil {
				continue
			}
			proof := tr.ReadProof
			item := "[tool_read, canonical] " + proof.ArtifactKind + " " + proof.Path +
				" sha256=" + proof.ContentSHA256
			if proof.ExactContentIncluded && strings.TrimSpace(proof.Content) != "" {
				item += " content=" + proof.Content
			} else if strings.TrimSpace(proof.ContentPreview) != "" {
				item += " preview=" + proof.ContentPreview
			}
			items = append(items, item)
			continue
		}
		proof := tr.ArtifactProof
		item := "[tool_artifact, canonical] " + proof.ArtifactKind + " " + proof.Path +
			" sha256=" + proof.ContentSHA256
		if proof.ExactContentIncluded && strings.TrimSpace(proof.Content) != "" {
			item += " content=" + proof.Content
		} else if strings.TrimSpace(proof.ContentPreview) != "" {
			item += " preview=" + proof.ContentPreview
		}
		items = append(items, item)
	}
	return items
}
