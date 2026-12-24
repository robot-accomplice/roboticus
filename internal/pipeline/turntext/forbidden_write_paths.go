package turntext

import (
	"regexp"
	"strings"
)

var (
	// Refused file-change verb matcher (#351):
	// Matches a refusal word followed by a file-mutation verb (including coordinated
	// verb lists like "change, edit, or delete", "open, edit, or delete", "rename and edit",
	// or "do not read ./a.txt and write"), "leave ... untouched", or "read-only".
	fileChangeVerbGroup = `(?:change|changing|changes|edit|editing|modify|modifying|touch|touching|delete|deleting|overwrite|overwriting|move|moving|rename|renaming|write|writing|update|updating|alter|altering|mutate|mutating|add|adding|create|creating|save|saving|make\s+any\s+changes|making\s+any\s+changes)`
	refusedFileChangeRE = regexp.MustCompile(
		`\b(?:do\s+not|don't|dont|must\s+not|mustn't|never|no\s+circumstances|should\s+not|shouldn't|without|instead\s+of|skip|avoid)\b` +
			`(?:\s+(?:just|ever|really|even|try\s+to|attempt\s+to))?` +
			`(?:(?:\s+(?:open|read|rename|change|edit|modify|touch|delete|overwrite|move|write|update|alter|add|create|save)(?:\s*,\s*|\s+(?:and|or)\s+)){0,4}\s+` + fileChangeVerbGroup +
			`|\s+read\s+\S+\s+and\s+(?:write|edit|update|modify|create|save))\b`,
	)
	leaveUntouchedRE    = regexp.MustCompile(`\bleave\b[^\n!?;]{0,60}\buntouched\b`)
	readOnlyCheckRE     = regexp.MustCompile(`\bread[\s-]only\b`)
	exceptClauseRE      = regexp.MustCompile(`\b(?:except|other\s+than|besides|apart\s+from|but\s+not)\b`)
	blanketRefusalObjRE = regexp.MustCompile(`\b(?:any\s+files?|anything|any\s+changes?|files)\b`)
)

type refusalAnalysis struct {
	forbidden            map[string]struct{}
	exempted             map[string]struct{}
	hasRefusedFileChange bool
	hasGenericRefusal    bool
	isBlanket            bool
}

func extractFilePathsFromSpan(span string) []string {
	var paths []string
	for _, tok := range strings.Fields(span) {
		cand := strings.TrimRight(strings.Trim(tok, `"'`+"`"+`,;!?()[]{}`), ".:;!?")
		if isLikelyFilePathTarget(cand) {
			paths = append(paths, cand)
		}
	}
	return paths
}

func analyzeFileChangeRefusals(lower string) refusalAnalysis {
	var res refusalAnalysis
	stripped := inlineURLStripPattern.ReplaceAllString(strings.ToLower(lower), " ")
	for _, sent := range splitRawSentences(stripped) {
		cleanedForIdx := dontForgetToStripRE.ReplaceAllString(sent, strings.Repeat(" ", 14))
		var matchStart, matchEnd int
		matched := false
		isReadOnly := false
		if loc := refusedFileChangeRE.FindStringIndex(cleanedForIdx); loc != nil {
			matchStart, matchEnd = loc[0], loc[1]
			matched = true
		} else if loc := leaveUntouchedRE.FindStringIndex(cleanedForIdx); loc != nil {
			matchStart, matchEnd = loc[0], loc[1]
			matched = true
		} else if loc := readOnlyCheckRE.FindStringIndex(cleanedForIdx); loc != nil {
			matchStart, matchEnd = loc[0], loc[1]
			matched = true
			isReadOnly = true
		}
		if !matched {
			continue
		}
		res.hasRefusedFileChange = true
		if isReadOnly {
			res.isBlanket = true
		}

		// Inspect the full matched text + tail after the match (needed for
		// "Leave ./main.go untouched" and "Do not read ./a.txt and write to ./b.txt").
		span := sent[matchStart:]
		tail := sent[matchEnd:]

		// Extract and remove any "except <path>" exemption before collecting forbidden paths.
		if exLoc := exceptClauseRE.FindStringIndex(span); exLoc != nil {
			for _, p := range extractFilePathsFromSpan(span[exLoc[1]:]) {
				if res.exempted == nil {
					res.exempted = make(map[string]struct{})
				}
				res.exempted[p] = struct{}{}
			}
			span = span[:exLoc[0]]
			if exTail := exceptClauseRE.FindStringIndex(tail); exTail != nil {
				tail = tail[:exTail[0]]
			}
		}

		// Stop at the first comma in tail so "Without changing ./util.go, fix ./main.go"
		// and "Do not touch ./a.txt, create ./b.txt instead" only protect the object of
		// the refused verb, not the following positive clause.
		if before, _, ok := strings.Cut(tail, ","); ok {
			span = sent[matchStart:matchEnd] + before
			tail = before
		}

		if blanketRefusalObjRE.MatchString(tail) {
			res.isBlanket = true
		}

		paths := extractFilePathsFromSpan(span)
		if len(paths) > 0 {
			for _, p := range paths {
				if _, isExempt := res.exempted[p]; isExempt {
					continue
				}
				if res.forbidden == nil {
					res.forbidden = make(map[string]struct{})
				}
				res.forbidden[p] = struct{}{}
			}
		} else {
			res.hasGenericRefusal = true
		}
	}

	// Pronoun/generic fallback ("Explain ./main.go. Don't modify the file.",
	// "Read ./main.go. Leave it untouched.", "Review ./main.go without making any changes."):
	// When a refused file-change names no explicit path and no exemption was declared,
	// protect the non-exempted paths in the prompt unless a positive write clause exists.
	if res.hasGenericRefusal && len(res.forbidden) == 0 && len(res.exempted) == 0 && !hasPositiveWriteClause(lower, res.forbidden) {
		for _, p := range extractFilePathsFromSpan(stripped) {
			if _, isExempt := res.exempted[p]; isExempt {
				continue
			}
			if res.forbidden == nil {
				res.forbidden = make(map[string]struct{})
			}
			res.forbidden[p] = struct{}{}
		}
	}

	return res
}

// ForbiddenWritePaths returns only the filesystem paths that are the object of
// a refused file change in prompt (#348, #351).
func ForbiddenWritePaths(prompt string) []string {
	res := analyzeFileChangeRefusals(strings.ToLower(prompt))
	if len(res.forbidden) == 0 {
		return nil
	}
	out := make([]string, 0, len(res.forbidden))
	for p := range res.forbidden {
		out = append(out, p)
	}
	return out
}

func forbiddenPathsInPrompt(lower string) map[string]struct{} {
	return analyzeFileChangeRefusals(lower).forbidden
}

// ForbidsAllArtifactWrites reports whether lower forbids all file changes
// (withholding write tools on focused_inspection), rather than forbidding only
// specific named path(s) while another file may be edited (#348, #351).
func ForbidsAllArtifactWrites(lower string) bool {
	res := analyzeFileChangeRefusals(lower)
	if !res.hasRefusedFileChange {
		return false
	}
	if len(res.exempted) > 0 || hasPositiveWriteClause(lower, res.forbidden) {
		return false
	}
	if res.isBlanket {
		return true
	}
	stripped := inlineURLStripPattern.ReplaceAllString(strings.ToLower(lower), " ")
	allPaths := extractFilePathsFromSpan(stripped)
	if len(allPaths) == 0 {
		return true
	}
	for _, p := range allPaths {
		if _, isForbidden := res.forbidden[p]; !isForbidden {
			// Another non-forbidden file is named in the request (e.g.
			// "Fix the bug in ./main.go ..., but don't change ./util.go."):
			// offer write tools and rely on ForbiddenWritePaths protection.
			return false
		}
	}
	return true
}
