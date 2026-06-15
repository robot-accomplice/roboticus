// Code organization: part of package memory, split from consolidation_distillation.go (~500-line cap).
package memory

import (
	"crypto/sha1"
	"encoding/hex"
	"strings"
)

type episodeFields struct {
	Outcome         string
	Learnings       []string
	FixPatterns     []string
	EvidenceRefs    []string
	QualityLabel    string
	HighQuality     bool
	OutcomePatterns []EpisodeOutcomePattern

	// Relations is the M8 surface: the (subject, relation, object) triples
	// extracted from the episode at AnalyzeEpisode time, persisted via
	// FormatForStorage's "Relations: ..." segment, and tallied across
	// high-quality episodes by phaseEpisodeDistillation for promotion into
	// knowledge_facts.
	Relations []EpisodeRelation
}

// parseEpisodeSummary pulls the enriched fields out of the pipe-delimited
// storage format written by EpisodeSummary.FormatForStorage. Fields the
// format omits become empty slices.
func parseEpisodeSummary(content string) episodeFields {
	fields := episodeFields{}
	if content == "" {
		return fields
	}
	for _, segment := range strings.Split(content, " | ") {
		segment = strings.TrimSpace(segment)
		if segment == "" {
			continue
		}
		switch {
		case strings.HasPrefix(segment, "Outcome: "):
			fields.Outcome = strings.TrimSpace(strings.TrimPrefix(segment, "Outcome: "))
		case strings.HasPrefix(segment, "Learnings: "):
			fields.Learnings = splitSemicolonList(strings.TrimPrefix(segment, "Learnings: "))
		case strings.HasPrefix(segment, "FixPatterns: "):
			fields.FixPatterns = splitSemicolonList(strings.TrimPrefix(segment, "FixPatterns: "))
		case strings.HasPrefix(segment, "EvidenceRefs: "):
			fields.EvidenceRefs = splitPipeList(strings.TrimPrefix(segment, "EvidenceRefs: "))
		case strings.HasPrefix(segment, "Quality: "):
			fields.QualityLabel = strings.TrimSpace(strings.TrimPrefix(segment, "Quality: "))
		case strings.HasPrefix(segment, "Relations: "):
			fields.Relations = parseRelationsList(strings.TrimPrefix(segment, "Relations: "))
		case strings.HasPrefix(segment, "OutcomePatterns: "):
			fields.OutcomePatterns = parseOutcomePatternList(strings.TrimPrefix(segment, "OutcomePatterns: "))
		}
	}
	// Only episodes we are confident about contribute to distillation so
	// failures and low-quality partials cannot drag patterns into semantic
	// memory.
	fields.HighQuality = fields.Outcome == "success" || fields.QualityLabel == "high" || fields.QualityLabel == "medium"
	return fields
}

func parseEpisodeSummaryStructured(content, contentJSON string) episodeFields {
	if summary, err := ParseEpisodeSummaryJSON(contentJSON); err == nil && summary != nil {
		return episodeFieldsFromSummary(summary)
	}
	return parseEpisodeSummary(content)
}

func episodeFieldsFromSummary(summary *EpisodeSummary) episodeFields {
	if summary == nil {
		return episodeFields{}
	}
	fields := episodeFields{
		Outcome:         strings.TrimSpace(summary.Outcome),
		Learnings:       append([]string(nil), summary.Learnings...),
		FixPatterns:     append([]string(nil), summary.FixPatterns...),
		EvidenceRefs:    append([]string(nil), summary.EvidenceRefs...),
		Relations:       append([]EpisodeRelation(nil), summary.Relations...),
		OutcomePatterns: append([]EpisodeOutcomePattern(nil), summary.OutcomePatterns...),
	}
	switch {
	case summary.ResultQuality >= 0.85:
		fields.QualityLabel = "high"
	case summary.ResultQuality >= 0.65:
		fields.QualityLabel = "medium"
	case summary.ResultQuality > 0:
		fields.QualityLabel = "low"
	}
	fields.HighQuality = fields.Outcome == "success" || fields.QualityLabel == "high" || fields.QualityLabel == "medium"
	return fields
}

// parseRelationsList decodes the "Relations: subj||rel||obj; subj||rel||obj"
// segment written by EpisodeSummary.FormatForStorage. Triples that don't
// match the three-part shape are silently dropped — the persisted format is
// well-defined and any malformed entry is more likely a corrupted row than
// a real signal worth chasing into the graph.
func parseRelationsList(s string) []EpisodeRelation {
	var out []EpisodeRelation
	for _, raw := range strings.Split(s, ";") {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		parts := strings.Split(trimmed, "||")
		if len(parts) != 3 {
			continue
		}
		subj := strings.TrimSpace(parts[0])
		rel := strings.TrimSpace(parts[1])
		obj := strings.TrimSpace(parts[2])
		if subj == "" || rel == "" || obj == "" {
			continue
		}
		out = append(out, EpisodeRelation{Subject: subj, Relation: rel, Object: obj})
	}
	return out
}

func parseOutcomePatternList(s string) []EpisodeOutcomePattern {
	var out []EpisodeOutcomePattern
	for _, raw := range strings.Split(s, ";") {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		parts := strings.Split(trimmed, "||")
		if len(parts) != 3 {
			continue
		}
		outcome := strings.TrimSpace(parts[0])
		kind := strings.TrimSpace(parts[1])
		value := strings.TrimSpace(parts[2])
		if outcome == "" || kind == "" || value == "" {
			continue
		}
		out = append(out, EpisodeOutcomePattern{
			Outcome: outcome,
			Kind:    kind,
			Value:   value,
		})
	}
	return out
}

func splitSemicolonList(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ";") {
		trimmed := strings.TrimSpace(part)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func splitPipeList(s string) []string {
	var out []string
	for _, part := range strings.Split(s, " | ") {
		trimmed := strings.TrimSpace(part)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func firstMatchingPattern(episodes []episodeFields, target string, pick func(episodeFields) []string) string {
	target = strings.ToLower(strings.TrimSpace(target))
	for _, ep := range episodes {
		for _, item := range pick(ep) {
			if strings.ToLower(strings.TrimSpace(item)) == target {
				return item
			}
		}
	}
	return ""
}

func shortHash(value string) string {
	sum := sha1.Sum([]byte(strings.ToLower(strings.TrimSpace(value))))
	return hex.EncodeToString(sum[:8])
}

func formatProceduralOutcomePattern(p EpisodeOutcomePattern) string {
	outcome := strings.TrimSpace(p.Outcome)
	kind := strings.TrimSpace(p.Kind)
	value := strings.TrimSpace(p.Value)
	if outcome == "" || kind == "" {
		return value
	}
	return outcome + "/" + kind + ": " + value
}
