package compaction

import (
	"context"
	"strings"

	"roboticus/internal/llm"
)

// StructuredDigestPrefix marks the structured summary header message produced by
// CompactWithOptions so later iterative compaction runs can locate and update it.
const StructuredDigestPrefix = "[session digest]\n"

// StructuredContext supplies structured executive-state fields and any prior digest
// summary so each compaction pass updates the running thread narrative iteratively
// (KOP-298).
type StructuredContext struct {
	Goal           string
	Progress       []string
	Decisions      []string
	NextSteps      []string
	PreviousDigest string
}

// IsEmpty reports whether no structured fields or previous digest were supplied.
func (sc StructuredContext) IsEmpty() bool {
	return strings.TrimSpace(sc.Goal) == "" &&
		len(sc.Progress) == 0 &&
		len(sc.Decisions) == 0 &&
		len(sc.NextSteps) == 0 &&
		strings.TrimSpace(sc.PreviousDigest) == ""
}

// CompactOptions configures an iterative structured compaction pass.
type CompactOptions struct {
	Structured                StructuredContext
	ModelName                 string
	MaxPreviousDigestRunes    int   // 0 uses defaultMaxPreviousDigestRunes
	UserVerbatimMaxRunes      int   // 0 uses defaultUserVerbatimMaxRunes; <0 disables long-user compaction
	DeduplicateAssistantEchoes *bool // nil defaults to true
}

// ExtractStructuredSummary finds the previous structured digest header in a prior
// digest message list, returning its body without the prefix (or "" if absent).
func ExtractStructuredSummary(msgs []llm.Message) string {
	for _, m := range msgs {
		if m.Role == repairRole && strings.HasPrefix(m.Content, StructuredDigestPrefix) {
			return strings.TrimSpace(strings.TrimPrefix(m.Content, StructuredDigestPrefix))
		}
	}
	return ""
}

// buildStructuredSummaryMessage formats the structured Goal/Progress/Decisions/NextSteps
// section deterministically, merging any previous digest iteratively. When an optional
// ChaffSummarizer is configured, it may condense the narrative; the fact-preservation
// proof always runs AFTER this message is assembled so no load-bearing token can be lost.
func (e *Engine) buildStructuredSummaryMessage(ctx context.Context, sc StructuredContext, maxPrevRunes int) (llm.Message, bool) {
	if sc.IsEmpty() {
		return llm.Message{}, false
	}

	deterministic := formatStructuredContext(sc, maxPrevRunes)
	body := deterministic
	if e.summarizer != nil && strings.TrimSpace(deterministic) != "" {
		prompt := "Update this structured session digest concisely while keeping Goal, Progress, Decisions, and Next steps:\n" + deterministic
		if out, err := e.summarizer.Summarize(ctx, prompt); err == nil {
			if trimmed := strings.TrimSpace(out); trimmed != "" {
				body = trimmed
			}
		}
	}
	if strings.TrimSpace(body) == "" {
		return llm.Message{}, false
	}
	return llm.Message{
		Role:    repairRole,
		Content: StructuredDigestPrefix + body,
	}, true
}

func formatStructuredContext(sc StructuredContext, maxPrevRunes int) string {
	var b strings.Builder
	writeSection := func(label string, items []string) {
		var clean []string
		for _, item := range items {
			if t := strings.TrimSpace(item); t != "" {
				clean = append(clean, t)
			}
		}
		if len(clean) == 0 {
			return
		}
		b.WriteString(label)
		b.WriteString(": ")
		b.WriteString(strings.Join(clean, "; "))
		b.WriteByte('\n')
	}
	if g := strings.TrimSpace(sc.Goal); g != "" {
		b.WriteString("Goal: ")
		b.WriteString(g)
		b.WriteByte('\n')
	}
	writeSection("Progress", sc.Progress)
	writeSection("Decisions", sc.Decisions)
	writeSection("Next steps", sc.NextSteps)
	if prev := boundPreviousDigest(sc.PreviousDigest, maxPrevRunes); prev != "" {
		b.WriteString("Previous digest:\n")
		b.WriteString(prev)
		b.WriteByte('\n')
	}
	return strings.TrimSpace(b.String())
}

const defaultMaxPreviousDigestRunes = 600

// boundPreviousDigest strips any nested "Previous digest:" chain so deterministic
// compaction never snowballs into an unbounded multi-level Russian-doll digest across
// turns, and bounds the carried prior summary to maxRunes (defaulting to
// defaultMaxPreviousDigestRunes when <= 0).
func boundPreviousDigest(raw string, maxRunes int) string {
	prev := strings.TrimSpace(raw)
	if prev == "" {
		return ""
	}
	if idx := strings.Index(prev, "Previous digest:"); idx >= 0 {
		prev = strings.TrimSpace(prev[:idx])
	}
	if prev == "" {
		return ""
	}
	if maxRunes <= 0 {
		maxRunes = defaultMaxPreviousDigestRunes
	}
	runes := []rune(prev)
	if len(runes) > maxRunes {
		return strings.TrimSpace(string(runes[:maxRunes])) + "..."
	}
	return prev
}
