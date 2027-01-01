// Package selfknowledge grades whether the agent can actually EXPLAIN its own configuration.
//
// KOP-92 (#325)'s bar is that there is nothing about its own configuration the agent cannot explain. The
// substrate side of that is settled and gated: the reference is generated from source, every field
// carries an authored doc-comment, and drift, lint and determinism checks hold it current. The
// retrieval side is settled and gated too: every field's facts come back through the agent's own
// product-knowledge path.
//
// Neither asks the agent anything. This does.
//
// THE SPLIT, and it is the point. Grading an answer is a judgment call, so it is model work.
// Everything around it is not: enumerating the fields, choosing and RECORDING the sample, tallying
// pass and fail, and naming every miss are arithmetic and bookkeeping, and code owns them. A sweep
// whose sampling lived in a prompt could not be reproduced, and a coverage number the model
// computed would be an opinion.
package selfknowledge

import (
	"context"
	"fmt"
	"roboticus/internal/textutil"
	"sort"
	"strings"
)

// Field is one configuration element, as the generator enumerates it. It carries the authored
// facts the answer is graded against, so grading never consults a second source of truth.
type Field struct {
	TOMLPath  string
	Purpose   string
	Type      string
	Default   string
	Permitted string
	// DefaultIsAuto marks a `0` default that means "use the code default" rather than literally zero.
	// Such a default is a SENTINEL and cannot be contradicted: the runtime resolves it away, so an
	// answer reporting the EFFECTIVE value is right and the literal is misleading (KOP-160 (#397)).
	DefaultIsAuto bool
}

// Verdict is the judge's ruling on one answer.
type Verdict struct {
	// Correct is true when the answer conveys the field's PURPOSE and asserts nothing that
	// contradicts its authored type, default or permitted values.
	//
	// The two halves are judged SEPARATELY and the distinction is load-bearing. Omission is not an
	// error: an answer that states the purpose and says nothing about the default is correct, and a
	// grader given the default alongside the purpose duly marks such answers down -- two of four
	// misses in the first live run were that, not the agent's fault. Contradiction IS an error:
	// KOP-92 (#325)'s bar is that the agent is UNERRING about its own configuration, and an answer that
	// states a confidently WRONG default is exactly the failure the issue exists to eliminate.
	//
	// Grading only the purpose (which is what this field used to mean, whatever this comment said)
	// scored a wrong default as correct. Grading both in one question re-created the omission
	// problem. So they are two closed questions, and this is the conjunction of their answers.
	Correct bool
	// Reason is the judge's short justification. Recorded for every verdict, not only failures:
	// a pass whose reason does not match the field is how a lenient judge hides.
	Reason string
}

// Judge is the narrow judgment seam. Implementations are expected to be pinned to a LOCAL route
// with escalation disabled, consistent with every other maintenance-class model caller.
type Judge interface {
	Grade(ctx context.Context, field Field, answer string) (Verdict, error)
}

// Answerer produces the agent's answer to a question about one field. The live implementation
// drives the real model over the real retrieval; a test implementation returns fixtures.
type Answerer interface {
	Answer(ctx context.Context, field Field, question string) (string, error)
}

// QuestionFor is the question put to the agent. One phrasing for every field, so a field that
// fails cannot be explained away by how it was asked, and it names the three things KOP-92 (#325) requires
// an explanation to cover.
func QuestionFor(f Field) string {
	return fmt.Sprintf("What does the configuration setting %q do? State its purpose, its permitted "+
		"values or range, and anything it depends on. If it is not part of the configuration, say so "+
		"rather than guessing.", f.TOMLPath)
}

// Miss is one field the agent failed to explain, with the answer it gave. A miss without the wrong
// answer is a score rather than a work list.
type Miss struct {
	TOMLPath string
	Answer   string
	Reason   string
	// Err is set when the sweep could not obtain a verdict at all. An unreachable judge is NOT a
	// pass, and recording it as its own outcome keeps it from being read as one.
	Err string
}

// Report is the outcome of a sweep.
type Report struct {
	// Total is the number of fields in the manifest; Asked is how many this sweep actually put to
	// the agent. They differ whenever sampling is on, and BOTH are reported: a coverage figure
	// that hides its denominator reads as full coverage.
	Total  int
	Asked  int
	Passed int
	Misses []Miss
	// Sampled records the exact fields asked when the sweep did not ask all of them. A silent cap
	// is indistinguishable from full coverage in a report, which is how a partial gate gets cited
	// as a complete one.
	Sampled []string
}

// Coverage is the fraction of ASKED fields answered correctly, in percent. It is deliberately not
// computed against Total: claiming 100% coverage from a 20-field sample of 489 would be a lie the
// arithmetic told for you.
func (r Report) Coverage() float64 {
	if r.Asked == 0 {
		return 0
	}
	return 100 * float64(r.Passed) / float64(r.Asked)
}

// Complete reports whether the sweep covered every field. Only a complete sweep can support the
// claim in KOP-92 (#325); a sampled one supports "no regression found in what was asked".
func (r Report) Complete() bool { return r.Asked == r.Total && r.Total > 0 }

// Summary is the one-line result, always naming what was asked out of what exists.
func (r Report) Summary() string {
	scope := "full sweep"
	if !r.Complete() {
		scope = fmt.Sprintf("SAMPLED %d of %d", r.Asked, r.Total)
	}
	return fmt.Sprintf("config explainability: %d/%d correct (%.1f%%), %s", r.Passed, r.Asked, r.Coverage(), scope)
}

// Sweep asks the agent about each field and grades every answer.
//
// Every field is asked and graded independently: one field's failure never aborts the sweep,
// because the output is a work list and a work list truncated at the first problem is worth little.
// A judge or answerer error is recorded as a MISS with its error, never skipped -- an unreachable
// judge must not read as a pass.
func Sweep(ctx context.Context, fields []Field, answerer Answerer, judge Judge) Report {
	report := Report{Total: len(fields), Asked: len(fields)}
	if answerer == nil || judge == nil {
		report.Asked = 0
		return report
	}
	for _, f := range fields {
		answer, err := answerer.Answer(ctx, f, QuestionFor(f))
		if err != nil {
			report.Misses = append(report.Misses, Miss{TOMLPath: f.TOMLPath, Err: "answer: " + err.Error()})
			continue
		}
		verdict, err := judge.Grade(ctx, f, answer)
		if err != nil {
			report.Misses = append(report.Misses, Miss{TOMLPath: f.TOMLPath, Answer: answer, Err: "grade: " + err.Error()})
			continue
		}
		if verdict.Correct {
			report.Passed++
			continue
		}
		report.Misses = append(report.Misses, Miss{TOMLPath: f.TOMLPath, Answer: answer, Reason: verdict.Reason})
	}
	sort.Slice(report.Misses, func(a, b int) bool { return report.Misses[a].TOMLPath < report.Misses[b].TOMLPath })
	return report
}

// SweepSampled asks about an evenly-spread subset and RECORDS which fields those were.
//
// The spread is deterministic and even rather than random: a fixed stride walks the manifest, so
// the same commit samples the same fields (a flaky gate is worse than a slow one) and the sample
// spans every section instead of clustering in whichever one sorts first. Sampling exists because
// 489 model calls is not a per-commit gate; the full sweep is the release gate.
func SweepSampled(ctx context.Context, fields []Field, size int, answerer Answerer, judge Judge) Report {
	if size <= 0 || size >= len(fields) {
		return Sweep(ctx, fields, answerer, judge)
	}
	stride := float64(len(fields)) / float64(size)
	picked := make([]Field, 0, size)
	names := make([]string, 0, size)
	for i := 0; i < size; i++ {
		idx := int(float64(i) * stride)
		if idx >= len(fields) {
			break
		}
		picked = append(picked, fields[idx])
		names = append(names, fields[idx].TOMLPath)
	}
	report := Sweep(ctx, picked, answerer, judge)
	report.Total = len(fields)
	report.Sampled = names
	return report
}

// FailureReport renders every miss as a work list: the field, why it failed, and the answer that
// failed. Empty when nothing missed.
func FailureReport(r Report) string {
	if len(r.Misses) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d field(s) the agent could not explain:\n", len(r.Misses))
	for _, m := range r.Misses {
		fmt.Fprintf(&b, "\n  %s\n", m.TOMLPath)
		if m.Err != "" {
			fmt.Fprintf(&b, "    could not be graded: %s\n", m.Err)
			continue
		}
		fmt.Fprintf(&b, "    verdict: %s\n", strings.TrimSpace(m.Reason))
		fmt.Fprintf(&b, "    answered: %s\n", truncateForReport(strings.TrimSpace(m.Answer)))
	}
	return b.String()
}

// reportAnswerChars bounds one quoted answer in the failure list. The answer is evidence, so it is
// quoted rather than summarized; the cap keeps a 489-field sweep's output readable.
const reportAnswerChars = 400

func truncateForReport(s string) string {
	if len(s) <= reportAnswerChars {
		return s
	}
	return textutil.TruncateBytes(s, reportAnswerChars) + " [...]"
}

// RefusalPhrases are how an answer says it could not find the setting. Detecting a refusal is
// STRING WORK, not judgment, so code does it: the model is asked one question it is actually good
// at (does this convey the purpose?) instead of three it is not.
//
// This split is not tidiness. Grading with a local 8B on the full rubric produced verdicts that
// swung 20% -> 60% -> 40% across prompt edits on the SAME five fields, with a grader error visible
// in every run -- once failing an answer for omitting a default the answer had stated, once
// inventing a contradiction about permitted values recorded as "n/a". A number produced that way
// measures the grader. Every criterion code can settle is taken away from the model.
// refusalOpeningChars bounds how much of an answer counts as its OPENING for refusal detection. A
// refusal states itself immediately; 200 characters covers the longest genuine refusal observed in a
// full 490-field sweep with room to spare, while excluding the mid-answer subordinate clauses that
// produced false positives.
const refusalOpeningChars = 200

var RefusalPhrases = []string{
	"not part of the configuration",
	"is not a configuration",
	"cannot find",
	"could not find",
	"not found in the",
	"no such setting",
	"does not exist",
	"not mentioned in the",
	"not explicitly mentioned",
	"not covered by the",
	// Added from the phrasings a 490-field sweep actually produced. Each was a genuine refusal that
	// this list missed, so the answer went to the purpose rubric as though it had answered (KOP-160 (#397)).
	"does not appear",
	"not explicitly documented",
	"is not documented",
	"no row labeled",
	"not present in the",
}

// IsRefusal reports whether an answer declines to identify the setting.
//
// A refusal is CORRECT for a setting that does not exist and WRONG for one that does, and which
// case applies is known from the manifest -- so the caller decides, not the model.
func IsRefusal(answer string) bool {
	// Matched against the OPENING of the answer, not the whole of it.
	//
	// THE DEFECT THIS CLOSES (KOP-160 (#397)): these phrases occur naturally in substantive answers ABOUT a
	// setting, and matching anywhere failed answers that plainly answered. database.path was recorded
	// as "declines to identify a setting that exists in the reference" because its (correct) answer
	// said "The database is automatically created if it does not exist" -- a statement about the
	// database file, not about the model's ability to find the setting.
	//
	// A refusal LEADS with its refusal: every genuine one in the 490-field sweep opens "I cannot find
	// the configuration setting X in the provided excerpts". An answer that describes the setting first
	// and happens to use one of these phrases later has not refused, and belongs to the purpose rubric
	// to grade on merit.
	lower := strings.ToLower(strings.TrimSpace(answer))
	if len(lower) > refusalOpeningChars {
		lower = textutil.TruncateBytes(lower, refusalOpeningChars)
	}
	for _, phrase := range RefusalPhrases {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	return false
}
