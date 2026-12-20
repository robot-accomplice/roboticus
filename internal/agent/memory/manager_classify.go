// manager_classify.go — turn classification and tool output summarization.
// Extracted from manager.go to keep file under 500-line cap.

package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"kopos/internal/core"
	"kopos/internal/llm"
	"kopos/internal/textutil"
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

// lowValueTurnMaxLen bounds the "short reply" class: a bare acknowledgement or bot
// self-status is content-free AND short. A longer reply that happens to contain one of
// these markers is treated as substantive and kept (precision over recall — memory is
// load-bearing, so we never suppress a reply that might carry a real fact).
const lowValueTurnMaxLen = 96

// greetingSeeds are the openers a pure-greeting reply must START with to even be
// considered social. A reply that does not begin with one of these is never treated as a
// greeting (so "Good news: the deploy passed" is kept — it starts with "good news", not a seed).
var greetingSeeds = []string{
	"how can i help", "how can i assist", "how may i help", "how may i assist",
	"what can i help you with", "nice to meet you", "you re welcome",
	"good morning", "good afternoon", "good evening", "greetings",
	"happy to help", "glad to help", "my pleasure",
	"hello there", "hi there", "hey there", "hello", "hey", "hi",
}

// socialPhrases are consumed after a greeting seed. If the whole message reduces to nothing
// once seeds + these are stripped, it is a pure greeting/pleasantry with no recallable fact.
// Ordered longest-first at match time so multi-word phrases win over their prefixes.
var socialPhrases = []string{
	"what can i help you with", "how can i help you", "how can i assist you",
	"how may i help you", "how may i assist you", "how are you doing",
	"how can i help", "how can i assist", "how may i help", "how may i assist",
	"hope you re doing well", "i m here to help", "i am here to help",
	"nice to meet you", "how are you", "you re welcome", "youre welcome",
	"happy to help", "glad to help", "my pleasure", "there", "today",
	"and", "so", "well", "again", "you", "with", "doing", "hope",
}

// lowValueShortMarkers only apply to a SHORT reply (see lowValueTurnMaxLen): bare
// acknowledgements and bot self-status. These recur verbatim and, once stored, get
// recalled and re-emitted — the self-reinforcing greeting/status loop this cures (#18).
// Written in punctuation-normalized form (apostrophes become spaces, so "i'm" -> "i m").
var lowValueShortMarkers = []string{
	"i m doing well", "i am doing well", "i m just a", "i am just a", "as an ai",
	"i m here to help", "i am here to help", "i m functioning", "i am functioning",
	"is there anything else", "anything else i can help", "let me know if you need",
}

// normalizeSocialText lowercases and replaces every non-alphanumeric rune with a space,
// then collapses runs of spaces. So "Hello, your balance is $42.17!" becomes
// "hello your balance is 42 17" — punctuation can no longer mask a word boundary.
func normalizeSocialText(content string) string {
	lower := strings.ToLower(content)
	var b strings.Builder
	b.Grow(len(lower))
	prevSpace := false
	for _, r := range lower {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevSpace = false
			continue
		}
		if !prevSpace {
			b.WriteByte(' ')
			prevSpace = true
		}
	}
	return strings.TrimSpace(b.String())
}

// shouldSkipLowValueTurnSummary reports whether an assistant reply is a pure greeting,
// bare acknowledgement, or bot self-status — content with no recallable fact. Storing such
// replies as durable working memory is the amplifier for the recall loop on a small local
// model (greeting → stored → recalled → re-emitted). Substantive replies are deliberately
// NOT filtered here: the whole-message social test keeps this high-precision, so a greeting
// that prefixes a real fact ("hello, your balance is $42") is KEPT. Failure/giveup replies
// are intentionally out of scope — a canned giveup and a real negative observation
// ("I couldn't find any errors in the logs") share surface form, so suppressing them by
// heuristic would silently drop load-bearing recall.
func shouldSkipLowValueTurnSummary(content string) bool {
	norm := normalizeSocialText(content)
	if norm == "" {
		return true
	}
	// Pure-greeting test: must start with a greeting seed, then reduce to empty once the
	// seed and any trailing social phrases are stripped. Anything substantive left => keep.
	if rest, seeded := stripLeadingPhrase(norm, greetingSeeds); seeded {
		for {
			rest = strings.TrimSpace(rest)
			if rest == "" {
				return true
			}
			next, ok := stripLeadingPhrase(rest, socialPhrases)
			if !ok {
				break
			}
			rest = next
		}
	}
	// Bare acknowledgement / bot self-status: only in a SHORT reply (a long reply containing
	// one of these markers is substantive and kept).
	if len(norm) <= lowValueTurnMaxLen {
		for _, m := range lowValueShortMarkers {
			if strings.Contains(norm, m) {
				return true
			}
		}
	}
	return false
}

// stripLeadingPhrase removes the longest matching phrase from the front of s (on a word
// boundary) and reports whether one matched. Phrases are tried longest-first so a multi-word
// phrase wins over a shorter prefix of it.
func stripLeadingPhrase(s string, phrases []string) (string, bool) {
	best := ""
	for _, p := range phrases {
		if p == s || strings.HasPrefix(s, p+" ") {
			if len(p) > len(best) {
				best = p
			}
		}
	}
	if best == "" {
		return s, false
	}
	return strings.TrimPrefix(strings.TrimPrefix(s, best), " "), true
}

// summarizeToolOutput produces a human-readable summary of a tool's output
// using the default character cap.
func summarizeToolOutput(toolName, content string) string {
	return summarizeToolOutputWithLimit(toolName, content, core.DefaultMemoryToolSummaryMaxChars)
}

// summarizeToolOutputWithLimit produces a human-readable summary of a tool's
// output capped to maxChars (non-positive uses core.DefaultMemoryToolSummaryMaxChars).
func summarizeToolOutputWithLimit(toolName, content string, maxChars int) string {
	if maxChars <= 0 {
		maxChars = core.DefaultMemoryToolSummaryMaxChars
	}
	trimmed := strings.TrimSpace(content)
	if len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') {
		if s, ok := summarizeJSON(toolName, trimmed, maxChars); ok {
			return s
		}
	}
	if text, isHTML := textutil.HTMLToText(content); isHTML {
		content = text
	}
	return toolName + ": " + safeUTF8Truncate(content, maxChars)
}

// summarizeJSON attempts to parse content as JSON and returns a concise summary.
func summarizeJSON(toolName, content string, maxChars int) (string, bool) {
	var arr []json.RawMessage
	if json.Unmarshal([]byte(content), &arr) == nil {
		return safeUTF8Truncate(fmt.Sprintf("%s: %d items returned", toolName, len(arr)), maxChars), true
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
		return safeUTF8Truncate(fmt.Sprintf("%s: error: %s", toolName, errMsg), maxChars), true
	}

	if raw, ok := obj["status"]; ok {
		var status string
		if json.Unmarshal(raw, &status) != nil {
			status = strings.Trim(string(raw), `"`)
		}
		return safeUTF8Truncate(fmt.Sprintf("%s: status=%s", toolName, status), maxChars), true
	}

	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	keyList := strings.Join(keys, ", ")
	return safeUTF8Truncate(fmt.Sprintf("%s: {%s}", toolName, keyList), maxChars), true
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
			if r == '.' && textutil.EndsWithTitleAbbreviation(s[:i]) {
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
