package turntext

import (
	"kopos/internal/pipeline/classify"
	"regexp"
	"strings"
)

var (
	inlineURLStripPattern = regexp.MustCompile(`https?://\S+`)
	// Matches an imperative or polite write/create/save/generate/draft directive
	// whose destination is a named path (e.g. "write a shell script to ./disk_check.sh",
	// "can you create ./main.go", "I need you to write a script to ./a.sh",
	// "read ./a.txt and then write the result to ./b.txt"). Requires a whole-word
	// verb at a clause boundary (or after a polite request prefix) so nouns and
	// identifiers like "the write function" or "./create_user.py" never match (#293).
	explanatoryQuestionPrefixRE = regexp.MustCompile(`^\s*(?:(?:can|could|would)\s+you\s+(?:please\s+)?)?(?:explain|describe|show\s+me|tell\s+me)\s+how\s+to\b|^\s*how\s+(?:do\s+i|can\s+i|to)\b|^\s*what\s+is\s+the\s+best\s+way\s+to\b`)
	writeClausePrefix           = `(?:^|[\n.;,]\s*|\band\s+(?:then\s+)?)(?:please\s+|(?:can|could|would|will)\s+you\s+(?:please\s+)?|i\s+(?:need|want|would\s+like)\s+you\s+to\s+|go\s+ahead\s+and\s+|help\s+me\s+(?:to\s+)?)?`
	writeVerbDirectPathRE = regexp.MustCompile(writeClausePrefix + `(?:create|write|save|generate|draft)\s+(?:the\s+file\s+)?["'` + "`" + `]?([^\s"'` + "`" + `,;!?()\[\]{}]+)["'` + "`" + `]?`)
	writeVerbToPathRE     = regexp.MustCompile(writeClausePrefix + `(?:create|write|save|generate|draft)\s+(?:(?:a|an|the)\s+)?(?:[a-z0-9_-]+\s+){0,5}?(?:to|in|into|at|as)\s+["'` + "`" + `]?([^\s"'` + "`" + `,;!?()\[\]{}]+)["'` + "`" + `]?`)
	namedFileExtRE        = regexp.MustCompile(`^(?:\.{1,2}/)?(?:[a-z0-9_][a-z0-9_.-]*/)*[a-z0-9_][a-z0-9_.-]*\.([a-z][a-z0-9]{0,10})$`)
	explicitPathPrefixRE  = regexp.MustCompile(`^(?:\.{1,2}/|~/|/[a-z0-9_.-]|[a-z]:[\\/][a-z0-9_.-])`)
)

// hasWriteToNamedPathDirective reports whether lower contains an imperative
// write/create/save/generate/draft instruction targeting a real filesystem path
// (any extension). Excludes abbreviations ("e.g.", "i.e."), bare "/", "and/or",
// domain names, and write verbs inside identifiers or questions.
func hasWriteToNamedPathDirective(lower string) bool {
	stripped := inlineURLStripPattern.ReplaceAllString(lower, " ")
	for _, re := range []*regexp.Regexp{writeVerbToPathRE, writeVerbDirectPathRE} {
		for _, m := range re.FindAllStringSubmatch(stripped, -1) {
			if len(m) >= 2 && isLikelyFilePathTarget(m[1]) {
				return true
			}
		}
	}
	return false
}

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

// IsExplanatoryHowToQuestion reports whether lower is a "how to / explain how
// to" question rather than an imperative instruction to create or modify a file.
func IsExplanatoryHowToQuestion(lower string) bool {
	return explanatoryQuestionPrefixRE.MatchString(strings.ToLower(lower))
}

func LooksLikeFilesystemAuthoringTurn(lower string) bool {
	if lower == "" || IsExplanatoryHowToQuestion(lower) {
		return false
	}
	if hasWriteToNamedPathDirective(lower) {
		return true
	}
	actionMarkers := []string{
		"write", "create", "generate", "save", "draft",
		"capture", "capturing",
	}
	targetMarkers := []string{
		"document", "report", "note", "file", "markdown",
		"vault", "folder", "directory",
	}
	return ContainsAnyMarker(lower, actionMarkers) && ContainsAnyMarker(lower, targetMarkers)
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
