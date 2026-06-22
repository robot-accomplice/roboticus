// manager_classify.go — turn classification and tool output summarization.
// Extracted from manager.go to keep file under 500-line cap.

package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// classifyTurnPrototypes are prototype texts for each turn type.
var classifyTurnPrototypes = map[TurnType]string{
	TurnFinancial: "financial transaction payment transfer balance wallet money send receive funds",
	TurnSocial:    "greeting hello thanks social conversation how are you good morning",
	TurnCreative:  "create write design compose generate build make produce draft",
	TurnReasoning: "analyze explain reason think evaluate compare understand research",
}

// classifyTurnWithEmbeddings uses cosine similarity against prototype embeddings.
func classifyTurnWithEmbeddings(ctx context.Context, ec *llm.EmbeddingClient, text string) (TurnType, bool) {
	queryVec, err := ec.EmbedSingle(ctx, text, llm.TaskClassification)
	if err != nil || len(queryVec) == 0 {
		return TurnReasoning, false
	}

	bestType := TurnReasoning
	bestSim := float64(0)
	const threshold = 0.3

	for turnType, proto := range classifyTurnPrototypes {
		protoVec, err := ec.EmbedSingle(ctx, proto, llm.TaskClassification)
		if err != nil {
			continue
		}
		sim := llm.CosineSimilarity(queryVec, protoVec)
		if sim > bestSim {
			bestSim = sim
			bestType = turnType
		}
	}

	if bestSim >= threshold {
		return bestType, true
	}
	return TurnReasoning, false
}

// classifyTurn determines the type of the most recent exchange.
func classifyTurn(messages []llm.Message) TurnType {
	for _, m := range messages {
		if m.Role == "tool" {
			return TurnToolUse
		}
	}

	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == "user" {
			lower := strings.ToLower(messages[i].Content)

			financialWords := []string{"transfer", "balance", "wallet", "payment", "usdc", "send funds"}
			count := 0
			for _, word := range financialWords {
				if strings.Contains(lower, word) {
					count++
				}
			}
			if count >= 2 {
				return TurnFinancial
			}

			socialWords := []string{"hello", "thanks", "thank you", "please", "how are you", "hi ", "hey ", "good morning", "good evening"}
			for _, word := range socialWords {
				if strings.Contains(lower, word) {
					return TurnSocial
				}
			}

			creativeWords := []string{"create", "write", "design", "compose", "generate"}
			for _, word := range creativeWords {
				if strings.Contains(lower, word) {
					return TurnCreative
				}
			}
			break
		}
	}

	return TurnReasoning
}

// contentIsFinancial reports whether the given memory content carries a financial
// signal, gating the 'financial_event' episodic label. See manager.go: the turn
// is tagged TurnFinancial from the user's wording, but the persisted row is the
// assistant reply, which may carry no financial signal at all. Shares core's
// single marker list with the db hygiene pass that quarantines pre-existing
// misclassified rows.
func contentIsFinancial(content string) bool {
	return core.ContentHasFinancialMarker(content)
}

// isToolFailure checks if tool output indicates an error.
func isToolFailure(output string) bool {
	lower := strings.ToLower(output)
	prefixes := []string{"error:", "failed:", "failure:", "fatal:", "panic:"}
	for _, p := range prefixes {
		if strings.HasPrefix(lower, p) {
			return true
		}
	}
	if strings.HasPrefix(lower, `{"error`) || strings.HasPrefix(lower, `{"err`) {
		return true
	}
	return false
}

// shouldSkipVolatileToolEventMemory reports whether a summarized tool output is
// too volatile or low-value to persist as a recallable memory.
//
// Root cause of the cron-job confabulation: tool outputs were stored as durable,
// recallable memories, so retrieval later resurfaced a stale record of a one-time
// mutation ("created cron job X") as if it were a current fact, and the model
// trusted it over the live cron list — inventing jobs that no longer exist. The
// authoritative state for such mutations lives in its owning table (cron_jobs,
// tasks), never in memory. Tool failures, rejections, empty/no-result outputs,
// and raw transport noise are likewise plumbing, not knowledge. Substantive data
// observations are deliberately NOT filtered here.
func shouldSkipVolatileToolEventMemory(content string) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	if lower == "" {
		return true
	}
	if isToolFailure(lower) || strings.Contains(lower, "rejected]") {
		return true
	}
	for _, marker := range []string{
		"no memories found", "no results", "0 results", "nothing found",
		"no matching", "no data found",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	// Raw HTTP status lines / header dumps are evidence plumbing, not knowledge.
	// summarizeToolOutput prepends a "toolname: " label, so strip that first.
	body := lower
	if i := strings.Index(body, ": "); i >= 0 && i < 24 {
		body = strings.TrimSpace(body[i+2:])
	}
	if strings.HasPrefix(body, "http/") ||
		strings.HasPrefix(body, "http 2") || strings.HasPrefix(body, "http 3") ||
		strings.HasPrefix(body, "http 4") || strings.HasPrefix(body, "http 5") {
		return true
	}
	// Mutable-state MUTATION records — true only until the next mutation. The
	// owning table (cron_jobs, tasks) is the source of truth, not memory.
	for _, mut := range []string{
		"created cron job", "deleted cron job", "updated cron job",
		"scheduled cron job", "created cron", "deleted cron",
		"created task", "deleted task", "cancelled task", "canceled task",
	} {
		if strings.Contains(lower, mut) {
			return true
		}
	}
	return false
}

// summarizeToolOutput produces a human-readable summary of a tool's output.
func summarizeToolOutput(toolName, content string) string {
	trimmed := strings.TrimSpace(content)
	if len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') {
		if s, ok := summarizeJSON(toolName, trimmed); ok {
			return s
		}
	}
	return toolName + ": " + safeUTF8Truncate(content, 150)
}

// summarizeJSON attempts to parse content as JSON and returns a concise summary.
func summarizeJSON(toolName, content string) (string, bool) {
	var arr []json.RawMessage
	if json.Unmarshal([]byte(content), &arr) == nil {
		return safeUTF8Truncate(fmt.Sprintf("%s: %d items returned", toolName, len(arr)), 150), true
	}

	var obj map[string]json.RawMessage
	if json.Unmarshal([]byte(content), &obj) != nil {
		return "", false
	}

	if raw, ok := obj["error"]; ok {
		var errMsg string
		if json.Unmarshal(raw, &errMsg) != nil {
			errMsg = strings.Trim(string(raw), `"`)
		}
		return safeUTF8Truncate(fmt.Sprintf("%s: error — %s", toolName, errMsg), 150), true
	}

	if raw, ok := obj["status"]; ok {
		var status string
		if json.Unmarshal(raw, &status) != nil {
			status = strings.Trim(string(raw), `"`)
		}
		return safeUTF8Truncate(fmt.Sprintf("%s: status=%s", toolName, status), 150), true
	}

	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	keyList := strings.Join(keys, ", ")
	return safeUTF8Truncate(fmt.Sprintf("%s: {%s}", toolName, keyList), 150), true
}

func truncate(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return safeUTF8Truncate(s, maxLen) + "..."
}

// extractFirstSentence returns the first sentence.
func extractFirstSentence(s string) string {
	for i, r := range s {
		if r == '.' || r == '?' || r == '!' || r == '\n' {
			// A period inside a title ("Dr.", "Prof.") is not a sentence end —
			// do not truncate "...is Dr. Priya Venkataraman" to "...is Dr".
			if r == '.' && endsWithTitleAbbreviation(s[:i]) {
				continue
			}
			if i > 0 {
				return s[:i]
			}
		}
		if i > 100 {
			return safeUTF8Truncate(s, 100)
		}
	}
	if len(s) > 100 {
		return safeUTF8Truncate(s, 100)
	}
	return s
}
