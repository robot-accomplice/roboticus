package pipeline

import (
	"regexp"
	"strings"
)

type ExpectedArtifactSpec struct {
	ArtifactKind string
	Path         string
	ExactContent string
}

type ArtifactPromptContract struct {
	ExpectedOutputs []ExpectedArtifactSpec
	SourceInputs    []string
}

type ArtifactContentMismatch struct {
	Path     string
	Expected string
	Actual   string
	Reason   string
}

type ArtifactConformance struct {
	Expected    []ExpectedArtifactSpec
	Missing     []ExpectedArtifactSpec
	Mismatched  []ArtifactContentMismatch
	Unexpected  []string
	MatchedPath []string
}

func (c ArtifactConformance) AllExactSatisfied() bool {
	return len(c.Expected) > 0 && len(c.Missing) == 0 && len(c.Mismatched) == 0
}

func (c ArtifactConformance) HasUnsatisfied() bool {
	return len(c.Missing) > 0 || len(c.Mismatched) > 0 || len(c.Unexpected) > 0
}

type ArtifactClaimConformance struct {
	Claimed          []string
	UnsupportedClaim []string
}

func (c ArtifactClaimConformance) HasUnsupported() bool {
	return len(c.UnsupportedClaim) > 0
}

type SourceArtifactConformance struct {
	ExpectedSources []string
	Unread          []string
	ReadPaths       []string
}

func (c SourceArtifactConformance) HasUnread() bool {
	return len(c.Unread) > 0
}

type artifactTargetMatch struct {
	Path  string
	Start int
	End   int
}

const artifactPathPatternSource = `(?:(?:[a-z]:)?[\\/])?(?:[^\s<>"')\]]+[\\/])*[a-z0-9_][a-z0-9_.-]*\.(?:md|markdown|txt|json|yaml|yml|toml)`

var artifactTargetPattern = regexp.MustCompile(`(?i)` + artifactPathPatternSource + `\b`)
var artifactContainerDirPattern = regexp.MustCompile(`(?i)\b(?:in|under|within)\s+((?:(?:[a-z]:)?[\\/])?(?:[^\s<>"')\]]+[\\/])+[^\s<>"')\].,:;]*)`)
var sourceArtifactRefPattern = regexp.MustCompile(`(?i)\b(?:read|inspect|open|parse|use|using|from)\s+(` + artifactPathPatternSource + `)\b`)
var sourceURLPattern = regexp.MustCompile(`https?://[^\s<>"')\]]+`)
var artifactAboutPhrasePattern = regexp.MustCompile(`(?i)\babout\s+([a-z0-9][a-z0-9 _-]{2,80}?)(?:[.;,]|$|\s+the\s+file\b|\s+do\s+not\b)`)
var artifactHeadingContainingPattern = regexp.MustCompile(`(?i)\bheading\s+containing\s+([a-z0-9][a-z0-9 _-]{2,80}?)(?:[.;,]|$|\s+do\s+not\b)`)

const artifactContentDirectivePattern = `(?:with\s+content|(?:should\s+)?contain(?:ing)?\s+exactly(?:\s+the\s+line)?)`

var inlineExactArtifactPattern = regexp.MustCompile(`(?is)(?:\bfile\s+\d+\s*:\s*)?(` + artifactPathPatternSource + `)\b(?:\s+(?:in|under|within|at)\s+([^\n\r\t:]{1,180}?))?\s+(?:that\s+)?` + artifactContentDirectivePattern + `\s*:?\s*`)
var ordinalExactContentPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?is)\b(?:the\s+)?first\b.{0,120}?\b` + artifactContentDirectivePattern + `\s*:?\s*`),
	regexp.MustCompile(`(?is)\b(?:the\s+)?second\b.{0,120}?\b` + artifactContentDirectivePattern + `\s*:?\s*`),
	regexp.MustCompile(`(?is)\b(?:the\s+)?third\b.{0,120}?\b` + artifactContentDirectivePattern + `\s*:?\s*`),
}
var postArtifactDirectivePattern = regexp.MustCompile(`(?im)\n(?:after\s+(?:writing|creating)\b|when\s+done\b|once\s+(?:written|created)\b|then\s+tell\b|tell\s+me\b|do\s+not\s+claim\b).*`)
var trailingArtifactBulletPattern = regexp.MustCompile(`(?m)\n[-*•]\s*$`)
var intraArtifactConnectorPattern = regexp.MustCompile(`(?is)\s+(?:and|then)\s+(?:create|write)\s*$`)

func ParseExpectedArtifactSpecs(prompt string) []ExpectedArtifactSpec {
	return ParseArtifactPromptContract(prompt).ExpectedOutputs
}

func ExpectedArtifactPaths(prompt string) []string {
	seen := map[string]struct{}{}
	var paths []string
	for _, spec := range ParseExpectedArtifactSpecs(prompt) {
		path := strings.TrimSpace(spec.Path)
		if path == "" {
			continue
		}
		key := strings.ToLower(path)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		paths = append(paths, path)
	}
	for _, target := range orderedArtifactTargets(prompt) {
		path := strings.TrimSpace(target.Path)
		if path == "" {
			continue
		}
		key := strings.ToLower(path)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		paths = append(paths, path)
	}
	return paths
}

func ExpectedArtifactContentPhrases(prompt string) []string {
	seen := map[string]struct{}{}
	var phrases []string
	for _, re := range []*regexp.Regexp{artifactAboutPhrasePattern, artifactHeadingContainingPattern} {
		for _, match := range re.FindAllStringSubmatch(prompt, -1) {
			if len(match) < 2 {
				continue
			}
			phrase := normalizeExpectedArtifactPhrase(match[1])
			if phrase == "" {
				continue
			}
			key := strings.ToLower(phrase)
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			phrases = append(phrases, phrase)
		}
	}
	return phrases
}

func ExpectedSourceURLs(prompt string) []string {
	seen := map[string]struct{}{}
	var urls []string
	for _, match := range sourceURLPattern.FindAllString(prompt, -1) {
		url := strings.TrimRight(strings.TrimSpace(match), ".,;:")
		if url == "" {
			continue
		}
		key := strings.ToLower(url)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		urls = append(urls, url)
	}
	return urls
}

func looksLikeArtifactWriteRetryTurn(content string) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	if lower == "" {
		return false
	}
	if !containsAnyMarker(lower, []string{"retry", "try again"}) {
		return false
	}
	if len(ExpectedArtifactPaths(content)) > 0 &&
		containsAnyMarker(lower, []string{"explicit path", "destination", "artifact", "write", "document", "note", "markdown", "file"}) {
		return true
	}
	return containsAnyMarker(lower, []string{
		"requested artifact write",
		"same document objective",
		"operator-provided destination/path",
	})
}

func normalizeExpectedArtifactPhrase(phrase string) string {
	phrase = strings.TrimSpace(phrase)
	phrase = strings.Trim(phrase, "`'\" \t\r\n")
	phrase = strings.Join(strings.Fields(phrase), " ")
	if len(phrase) < 3 {
		return ""
	}
	return phrase
}

func ParseArtifactPromptContract(prompt string) ArtifactPromptContract {
	if strings.TrimSpace(prompt) == "" {
		return ArtifactPromptContract{}
	}
	baseDir := explicitArtifactContainerDir(prompt)
	targets := orderedArtifactTargets(prompt)
	inlineSpecs := parseInlineExpectedArtifactSpecs(prompt, baseDir)
	expected := inlineSpecs
	if len(inlineSpecs) > 0 && len(inlineSpecs) == len(targets) {
		expected = inlineSpecs
		return ArtifactPromptContract{
			ExpectedOutputs: expected,
			SourceInputs:    classifySourceArtifactRefs(prompt, expected),
		}
	}
	ordinalSpecs := parseOrdinalExpectedArtifactSpecs(prompt, baseDir)
	if len(ordinalSpecs) > len(inlineSpecs) {
		expected = ordinalSpecs
	}
	return ArtifactPromptContract{
		ExpectedOutputs: expected,
		SourceInputs:    classifySourceArtifactRefs(prompt, expected),
	}
}
