package llm

// EmbeddingPrefixSchemeID identifies the current task-prefix scheme. Bump it to
// invalidate every persisted vector when the prefix mapping changes (it is part
// of the embedding_version fingerprint).
const EmbeddingPrefixSchemeID = "nomic-task-v1"

// EmbedTask selects the nomic-embed-text task-instruction prefix. nomic v1.5 is
// trained to require these prefixes; embedding raw text is out-of-distribution
// and yields fragile, runtime-sensitive cosine margins (see the 2026-06-06 RCA:
// an ollama 0.24->0.30 runtime update shifted prefix-less vectors past a
// calibrated guard floor).
type EmbedTask int

const (
	// TaskClustering — symmetric similarity / dedup / divergence. The default.
	TaskClustering EmbedTask = iota
	// TaskSearchQuery — the query side of asymmetric retrieval.
	TaskSearchQuery
	// TaskSearchDocument — the document side of asymmetric retrieval.
	TaskSearchDocument
	// TaskClassification — category assignment.
	TaskClassification
)

// taskPrefix returns the nomic instruction prefix for a task (format
// "<task>: <text>").
func taskPrefix(t EmbedTask) string {
	switch t {
	case TaskSearchQuery:
		return "search_query: "
	case TaskSearchDocument:
		return "search_document: "
	case TaskClassification:
		return "classification: "
	default:
		return "clustering: "
	}
}

// applyTaskPrefix prepends the task prefix to each text.
func applyTaskPrefix(t EmbedTask, texts []string) []string {
	p := taskPrefix(t)
	out := make([]string, len(texts))
	for i, s := range texts {
		out[i] = p + s
	}
	return out
}
