package turntext

import (
	"kopos/internal/pipeline/classify"
	"regexp"
	"strings"
)

var (
	inlineURLStripPattern = regexp.MustCompile(`https?://\S+`)
	// Clause-level question detectors (#318, #326).
	explanatoryHowToClauseRE = regexp.MustCompile(`^\s*(?:(?:can|could|would)\s+you\s+(?:please\s+)?)?(?:explain|describe|show\s+me|tell\s+me)\s+how\s+to\b|^\s*how\s+(?:do\s+i|can\s+i|to)\b|^\s*what\s+is\s+the\s+best\s+way\s+to\b`)
	whyOrWhatQuestionRE      = regexp.MustCompile(`^\s*(?:why|what)\s+(?:does|do|did|is|are|was|were|happens|happened|would|will|can|could|should)\b`)
	// Optional and refusal framing detectors (#327).
	optionalWriteClauseRE = regexp.MustCompile(`\b(?:you\s+may(?:\s+also)?|you\s+can\s+also|you\s+could\s+also|optionally|feel\s+free\s+to|if\s+you(?:'d|\s+would)\s+like(?:\s+to)?)\b`)
	refusedWriteClauseRE  = regexp.MustCompile(`^\s*(?:do\s+not|don't|dont|never)\b|\b(?:do\s+not|don't|dont|never|without|no\s+need\s+to)\s+(?:also\s+)?(?:create|write|save|generate|draft|output|put|store|modify|edit|creating|writing|saving|generating|drafting)\b`)
	// Clause splitter for ", then" / "and then" within a sentence (#326).
	thenClauseSplitRE = regexp.MustCompile(`(?:\s*,\s*|\s+and\s+)then\s+`)

	// Matches an imperative or polite write/create/save/generate/draft directive
	// whose destination is a named path (e.g. "write a shell script to ./disk_check.sh",
	// "can you create ./main.go", "I need you to write a script to ./a.sh",
	// "Then create ./deploy.sh that does it."). Requires a whole-word verb at a
	// clause boundary (or after a polite/then prefix) so nouns and identifiers
	// like "the write function" or "./create_user.py" never match (#293, #326).
	writeClausePrefix         = `(?:^|[\n.;,]\s*|\band\s+(?:then\s+)?)(?:then\s+)?(?:please\s+|(?:can|could|would|will)\s+you\s+(?:please\s+)?|i\s+(?:need|want|would\s+like)\s+you\s+to\s+|go\s+ahead\s+and\s+|help\s+me\s+(?:to\s+)?)?`
	writeVerbDirectPathRE     = regexp.MustCompile(writeClausePrefix + `(?:create|write|save|generate|draft)\s+(?:the\s+file\s+)?["'` + "`" + `]?([^\s"'` + "`" + `,;!?()\[\]{}]+)["'` + "`" + `]?`)
	writeVerbToPathRE         = regexp.MustCompile(writeClausePrefix + `(?:create|write|save|generate|draft)\s+(?:(?:a|an|the)\s+)?(?:[a-z0-9_-]+\s+){0,5}?(?:to|in|into|at|as)\s+["'` + "`" + `]?([^\s"'` + "`" + `,;!?()\[\]{}]+)["'` + "`" + `]?`)
	questionAndDirectCreateRE = regexp.MustCompile(`\band\s+(?:create|write|save|generate|draft)\s+(?:the\s+file\s+)?["'` + "`" + `]?([^\s"'` + "`" + `,;!?()\[\]{}]+)["'` + "`" + `]?`)

	// Direct-object and destination artifact patterns (#327): require the write
	// verb to govern the file/note/document directly or as its destination, so
	// unrelated mentions ("the size of a file", "about a lost document") do not
	// force an artifact write.
	writeVerbArtifactObjectRE = regexp.MustCompile(`\b(?:create|write|save|generate|draft|capture|capturing|make|add|update|edit)\s+(?:(?:a|an|the|my|this|that|new|short|brief|detailed|markdown|obsidian|two|three|2|3)\s+){0,3}(?:file|files|document|documents|doc|docs|note|notes|report|reports|markdown|vault|folder|directory)\b`)
	writeVerbArtifactDestRE   = regexp.MustCompile(`\b(?:create|write|save|generate|draft|capture|capturing)\b[^.!?;]{0,60}?\b(?:to|into|in|at|as)\s+(?:(?:a|an|the|my|this|that|new|markdown|obsidian)\s+){0,3}(?:file|files|document|documents|doc|docs|note|notes|report|reports|markdown|vault|folder|directory)\b`)

	namedFileExtRE       = regexp.MustCompile(`^(?:\.{1,2}/)?(?:[a-z0-9_][a-z0-9_.-]*/)*[a-z0-9_][a-z0-9_.-]*\.([a-z][a-z0-9]{0,10})$`)
	explicitPathPrefixRE = regexp.MustCompile(`^(?:\.{1,2}/|~/|/[a-z0-9_.-]|[a-z]:[\\/][a-z0-9_.-])`)
)

func isLikelyFilePathTarget(raw string) bool {
	cand := strings.TrimRight(strings.TrimSpace(raw), ".:;!?")
	if cand == "" || cand == "/" || cand == "./" || cand == "../" || cand == "~" || cand == "~/" {
		return false
	}
	if cand == "and/or" || cand == "or/and" || cand == "e.g" || cand == "i.e" || cand == "etc" || cand == "vs" {
		return false
	}
	if explicitPathPrefixRE.MatchString(cand) {
		return true
	}
	if m := namedFileExtRE.FindStringSubmatch(cand); len(m) == 2 {
		if !strings.Contains(cand, "/") && (isCommonDomainTLD(m[1]) || cand == "node.js" || cand == "next.js" || cand == "vue.js" || cand == "react.js") {
			return false
		}
		return true
	}
	return false
}

func isCommonDomainTLD(ext string) bool {
	switch ext {
	case "com", "org", "net", "io", "ai", "dev", "gov", "edu":
		return true
	default:
		return false
	}
}

// splitAuthoringClauses splits lower into sentence- and "then"-delimited clauses
// without breaking on dots inside file paths like "./backup.sh" or "guide.md".
func splitAuthoringClauses(lower string) []string {
	stripped := inlineURLStripPattern.ReplaceAllString(strings.ToLower(lower), " ")
	var sentences []string
	start := 0
	for i := 0; i < len(stripped); i++ {
		c := stripped[i]
		isBreak := c == '\n' || c == '?' || c == '!' || c == ';'
		if c == '.' && (i+1 == len(stripped) || stripped[i+1] == ' ' || stripped[i+1] == '\t' || stripped[i+1] == '\n' || stripped[i+1] == '\r') {
			isBreak = true
		}
		if isBreak {
			if seg := strings.TrimSpace(stripped[start:i]); seg != "" {
				sentences = append(sentences, seg)
			}
			start = i + 1
		}
	}
	if seg := strings.TrimSpace(stripped[start:]); seg != "" {
		sentences = append(sentences, seg)
	}

	var clauses []string
	for _, sent := range sentences {
		parts := thenClauseSplitRE.Split(sent, -1)
		for _, p := range parts {
			if p = strings.TrimSpace(p); p != "" {
				clauses = append(clauses, p)
			}
		}
	}
	return clauses
}

func isQuestionClause(clause string) bool {
	return explanatoryHowToClauseRE.MatchString(clause) || whyOrWhatQuestionRE.MatchString(clause)
}

func clauseHasWriteToNamedPath(clause string) bool {
	if optionalWriteClauseRE.MatchString(clause) || refusedWriteClauseRE.MatchString(clause) {
		return false
	}
	if whyOrWhatQuestionRE.MatchString(clause) {
		return false
	}
	if explanatoryHowToClauseRE.MatchString(clause) {
		// Inside a "show me how to ..." clause, only a separate verb with its own
		// direct file target ("... and create ./main.go") is a write request;
		// "... and write to ./out.txt" has no direct object and is part of the question (#326).
		for _, m := range questionAndDirectCreateRE.FindAllStringSubmatch(clause, -1) {
			if len(m) >= 2 && isLikelyFilePathTarget(m[1]) {
				return true
			}
		}
		return false
	}
	for _, re := range []*regexp.Regexp{writeVerbToPathRE, writeVerbDirectPathRE} {
		for _, m := range re.FindAllStringSubmatch(clause, -1) {
			if len(m) >= 2 && isLikelyFilePathTarget(m[1]) {
				return true
			}
		}
	}
	return false
}

func clauseHasArtifactWrite(clause string) bool {
	if optionalWriteClauseRE.MatchString(clause) || refusedWriteClauseRE.MatchString(clause) {
		return false
	}
	if clauseHasWriteToNamedPath(clause) {
		return true
	}
	if isQuestionClause(clause) {
		return false
	}
	return writeVerbArtifactObjectRE.MatchString(clause) || writeVerbArtifactDestRE.MatchString(clause)
}

// HasOptionalWriteClause reports whether lower contains an optional file-write
// suggestion ("you may also write it to a file", "optionally save to ...") so
// turn policy can keep write_file available without requiring a write (#327).
func HasOptionalWriteClause(lower string) bool {
	for _, clause := range splitAuthoringClauses(lower) {
		if optionalWriteClauseRE.MatchString(clause) &&
			(writeVerbArtifactObjectRE.MatchString(clause) ||
				writeVerbArtifactDestRE.MatchString(clause) ||
				writeVerbToPathRE.MatchString(clause) ||
				writeVerbDirectPathRE.MatchString(clause)) {
			return true
		}
	}
	return false
}

// IsExplanatoryHowToQuestion reports whether lower is purely an explanatory
// ("how to / explain how to") or diagnostic ("why / what") question with no
// imperative authoring clause (#318, #326).
func IsExplanatoryHowToQuestion(lower string) bool {
	clauses := splitAuthoringClauses(lower)
	if len(clauses) == 0 || !isQuestionClause(clauses[0]) {
		return false
	}
	for _, clause := range clauses {
		if clauseHasArtifactWrite(clause) {
			return false
		}
	}
	return true
}

func LooksLikeFilesystemAuthoringTurn(lower string) bool {
	if strings.TrimSpace(lower) == "" {
		return false
	}
	for _, clause := range splitAuthoringClauses(lower) {
		if clauseHasArtifactWrite(clause) {
			return true
		}
	}
	return false
}

func LooksLikeInspectionBackedArtifactAuthoring(content string, cl classify.TurnClassification) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	if lower == "" || !LooksLikeFilesystemAuthoringTurn(lower) {
		return false
	}

	reportMarkers := []string{
		"report", "inventory", "summary", "table", "fields",
		"ordered by", "sorted by", "order them",
	}
	sourceMarkers := []string{
		"project", "projects", "repo", "repos", "repository", "repositories",
		"code folder", "code directory", "workspace", "vault", "folder", "directory",
		"remote origin", "origin repo", "git",
	}
	targetBacked := LooksLikeFocusedInspectionTurn(content, cl.LeansInspection()) ||
		ContainsAnyMarker(lower, []string{"code folder", "code directory", "workspace", "desktop vault", "desktop"}) ||
		len(ExtractInspectionPathCandidates(content)) > 0
	return targetBacked && ContainsAnyMarker(lower, reportMarkers) && ContainsAnyMarker(lower, sourceMarkers)
}

func LooksLikeSourceBackedCodeTask(content string) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	if lower == "" {
		return false
	}
	actionMarkers := []string{
		"refactor", "fix", "debug", "modify", "update", "extend",
		"rewrite", "migrate", "optimize", "support hot-reload",
		"add support", "rollback on failure", "emit structured change events",
	}
	targetMarkers := []string{
		"parser", "implementation", "codebase", "repository", "repo",
		"module", "function", "service", "handler", "pipeline",
		"config", "configuration", "current repository", "current codebase",
	}
	return ContainsAnyMarker(lower, actionMarkers) && ContainsAnyMarker(lower, targetMarkers)
}
