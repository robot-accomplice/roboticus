package turntext

import (
	"kopos/internal/pipeline/classify"
	"regexp"
	"strings"
)

var (
	inlineURLStripPattern = regexp.MustCompile(`https?://\S+`)
	// Clause-level question and descriptive-sentence detectors (#318, #326, #346, #348).
	explanatoryHowToClauseRE = regexp.MustCompile(`^\s*(?:(?:can|could|would)\s+you\s+(?:please\s+)?)?(?:explain|describe|show\s+me|tell\s+me)\s+(?:how\s+to|what\b)|^\s*how\s+(?:do\s+i|can\s+i|to)\b|^\s*what\s+is\s+the\s+best\s+way\s+to\b`)
	whyOrWhatQuestionRE      = regexp.MustCompile(`^\s*(?:(?:why|what|which|when|where|who)\b|(?:did|do|does|is|are|was|were|have|has)\s+you\b|(?:did|does|is|are|was|were|have|has)\s+(?:it|this|that|the)\b)`)
	politeRequestPrefixRE    = regexp.MustCompile(`^\s*(?:can|could|would|will)\s+you\s+(?:please\s+)?`)
	descriptiveStatementRE   = regexp.MustCompile(`^\s*(?:i\s+(?:tried|attempted|wanted|used|had)\b|(?:the|this|that|a|an)\s+[a-z0-9_-]+\s+(?:can|could|should|would|may|might|does|did|will)\b|(?:users|people|developers|admins|clients|agents)\s+(?:can|could|may|should|might)\b|list\s+(?:the\s+|all\s+)?(?:tools|commands|functions|methods|scripts)\s+that\b)`)
	// Optional and refusal framing detectors (#327, #334, #346, #348).
	optionalWriteClauseRE = regexp.MustCompile(`\b(?:you\s+may(?:\s+also)?|you\s+can\s+also|you\s+could\s+also|optionally|feel\s+free\s+to|if\s+you(?:'d|\s+would)\s+like(?:\s+to)?)\b`)
	refusedWritePrefixRE  = regexp.MustCompile(`^\s*(?:please\s+)?(?:(?:you\s+)?(?:must\s+not|mustn't|should\s+not|shouldn't|should\s+never)|i\s+(?:don't|do\s+not)\s+want\s+you\s+to|under\s+no\s+circumstances|do\s+not|don't|dont|never|without|no\s+need\s+to)\b`)
	// Refusal anywhere in a prompt (excluding positive "don't/do not forget to") (#348).
	anyRefusalRE          = regexp.MustCompile(`\b(?:do\s+not|don't|dont|must\s+not|mustn't|never|no\s+circumstances|should\s+not|shouldn't|without|instead\s+of|skip|avoid|read[\s-]only)\b|\bleave\b[^\n!?;]{0,60}\buntouched\b`)
	dontForgetToStripRE   = regexp.MustCompile(`\b(?:don't|do\s+not)\s+forget\s+to\b`)
	// Explicit contrast/pivot prefixes after a refusal clause ("Do not touch ./a.txt, just write ./b.txt",
	// "Never mind the tests, write ./main.go", "Without asking questions, create ./setup.sh") (#346, #348).
	refusalPivotStartRE = regexp.MustCompile(`^\s*(?:never\s+mind\b|without\s+[a-z]+ing\b)`)
	// Clause splitters within a sentence (#326, #334).
	intraSentenceSplitRE = regexp.MustCompile(`(?:\s*,\s*|\s+and\s+)then\s+|(?:\s*,\s*|\s+)but\s+|\s*,\s*and\s+`)
	withoutSplitRE       = regexp.MustCompile(`\s+without\s+`)

	// Leading polite/connector prefix stripped before checking a clause's head verb (#334, #340).
	clauseLeadingPrefixRE = regexp.MustCompile(`^\s*(?:and\s+)?(?:then\s+)?(?:(?:don't|do\s+not)\s+forget\s+to\s+|just\s+|please\s+|(?:can|could|would|will)\s+you\s+(?:please\s+)?|i\s+(?:need|want|would\s+like)\s+you\s+to\s+|go\s+ahead\s+and\s+|help\s+me\s+(?:to\s+)?|let(?:'s|\s+us)\s+(?:(?:start|begin)\s+by\s+)?)*`)

	// Unified write verb list shared across all path and artifact-object checks (#334, #340).
	writeVerbGroup = `(?:create|write|save|generate|draft|capture|capturing|update|edit|add|append|put|export|make)`
	writeVerbSet   = map[string]struct{}{
		"create": {}, "write": {}, "save": {}, "generate": {}, "draft": {},
		"capture": {}, "capturing": {}, "update": {}, "edit": {},
		"add": {}, "append": {}, "put": {}, "export": {}, "make": {},
	}
	// Splits on " and " or "," when immediately followed by an optional "just "/"please "
	// and a write verb, so "Read ./a.txt and write the summary to ./b.txt" and
	// "Without asking questions, create ./setup.sh" split cleanly while
	// "write a and b to ./x" stays one clause (#340).
	verbLeadSplitRE = regexp.MustCompile(`(?:,\s*|\s+and\s+)((?:(?:just|please)\s+)*` + writeVerbGroup + `\b)`)
	artifactNounSet = map[string]struct{}{
		"file": {}, "files": {}, "document": {}, "documents": {}, "doc": {}, "docs": {},
		"note": {}, "notes": {}, "report": {}, "reports": {}, "markdown": {},
		"vault": {}, "folder": {}, "directory": {},
	}
	// Phrase boundaries that end a direct-object noun phrase (#334).
	objectPhraseStopWords = map[string]struct{}{
		"that": {}, "which": {}, "of": {}, "about": {}, "for": {}, "to": {}, "from": {},
		"in": {}, "into": {}, "at": {}, "as": {}, "with": {}, "on": {},
		"if": {}, "when": {}, "where": {}, "who": {}, "whose": {}, "without": {},
	}
	// Relative-clause boundaries after which destination prepositions belong to an
	// embedded description (e.g. "Write a function that takes a path to a file") (#334).
	relativeClauseStopWords = map[string]struct{}{
		"that": {}, "which": {}, "who": {}, "whose": {}, "where": {}, "when": {}, "if": {},
	}
	destPrepositions = map[string]struct{}{
		"to": {}, "into": {}, "in": {}, "at": {}, "as": {},
	}

	questionAndDirectCreateRE = regexp.MustCompile(`\band\s+` + writeVerbGroup + `\s+(?:the\s+file\s+)?["'` + "`" + `]?([^\s"'` + "`" + `,;!?()\[\]{}]+)["'` + "`" + `]?`)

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

// splitAuthoringClauses splits lower into sentence-, "then"-, "but"-, ", and"-,
// and "without"-delimited clauses without breaking on dots inside file paths
// like "./backup.sh" or "guide.md" (#326, #334).
func splitAuthoringClauses(lower string) []string {
	stripped := inlineURLStripPattern.ReplaceAllString(strings.ToLower(lower), " ")
	var sentences []string
	var sentEndedWithQ []bool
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
				sentEndedWithQ = append(sentEndedWithQ, c == '?')
			}
			start = i + 1
		}
	}
	if seg := strings.TrimSpace(stripped[start:]); seg != "" {
		sentences = append(sentences, seg)
		sentEndedWithQ = append(sentEndedWithQ, false)
	}

	var clauses []string
	for idx, sent := range sentences {
		isPoliteRequest := politeRequestPrefixRE.MatchString(sent) && !explanatoryHowToClauseRE.MatchString(sent)
		sentIsQuestion := isQuestionClause(sent) || (sentEndedWithQ[idx] && !isPoliteRequest)
		sentIsDescriptive := descriptiveStatementRE.MatchString(sent)
		sentIsRefusal := hasSentenceRefusal(sent)

		// In question, descriptive, or refusal sentences, do NOT split on ", and"
		// (only split on ", then" / "and then" / "but") so coordinated verb lists
		// ("Do not open, edit, or delete ./main.go", "How do I open ./main.go, edit
		// the file, and close it?", "The tool can read files, create files, and
		// delete files") never lose their governing refusal or question (#346).
		var primaryParts []string
		if sentIsQuestion || sentIsDescriptive || sentIsRefusal {
			primaryParts = splitThenAndButOnly(sent)
		} else {
			primaryParts = intraSentenceSplitRE.Split(sent, -1)
		}

		for _, part := range primaryParts {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			var subParts []string
			switch {
			case sentIsQuestion || sentIsDescriptive:
				// Never split a question or descriptive statement on "," or " and "
				// before a write verb (#346).
				subParts = []string{part}
			case sentIsRefusal:
				// A refusal sentence ("Do not change, edit, or delete ./main.go")
				// only splits at an explicit contrast pivot: ", just <verb>" or
				// after "never mind ..." / "without <gerund> ..., <verb>" (#346).
				subParts = splitRefusalPivot(part)
			default:
				subParts = splitBeforeWriteVerb(part, true)
			}
			for _, sp := range subParts {
				// Split before "without " while keeping "without " at the start of the
				// trailing sub-clause so it is classified as a refusal without cancelling
				// a preceding write instruction ("Write ./out.txt without creating a backup").
				wParts := withoutSplitRE.Split(sp, -1)
				for i, wp := range wParts {
					wp = strings.TrimSpace(wp)
					if wp == "" {
						continue
					}
					if i > 0 {
						wp = "without " + wp
					}
					clauses = append(clauses, wp)
				}
			}
		}
	}
	return clauses
}

var thenAndButSplitRE = regexp.MustCompile(`(?:\s*,\s*|\s+and\s+)then\s+|(?:\s*,\s*|\s+)but\s+`)

func splitThenAndButOnly(sent string) []string {
	return thenAndButSplitRE.Split(sent, -1)
}

var commaJustWriteVerbRE = regexp.MustCompile(`,\s*(just\s+` + writeVerbGroup + `\b)`)
var commaAnyWriteVerbRE = regexp.MustCompile(`,\s*(` + writeVerbGroup + `\b)`)

// splitRefusalPivot splits a refusal sentence ONLY at an explicit positive
// pivot: ", just <writeVerb>" (e.g. "Do not touch ./a.txt, just write ./b.txt"),
// or ", <writeVerb>" after "never mind ..." / "without <verbing> ..."
// (e.g. "Never mind the tests, write ./main.go", "Without asking questions,
// create ./setup.sh"). Lists under "Do not ..." ("Do not open, edit, or delete
// ./main.go") stay intact as one refused clause (#346).
func splitRefusalPivot(part string) []string {
	re := commaJustWriteVerbRE
	if refusalPivotStartRE.MatchString(part) {
		re = commaAnyWriteVerbRE
	}
	loc := re.FindStringSubmatchIndex(part)
	if loc == nil {
		return []string{part}
	}
	left := strings.TrimSpace(part[:loc[0]])
	right := strings.TrimSpace(part[loc[2]:])
	var out []string
	if left != "" {
		out = append(out, left)
	}
	if right != "" {
		out = append(out, right)
	}
	return out
}

// splitBeforeWriteVerb divides part at "," or (when allowAnd is true) " and "
// only when a write verb (with optional "just "/"please ") follows (#340).
func splitBeforeWriteVerb(part string, allowAnd bool) []string {
	matches := verbLeadSplitRE.FindAllStringSubmatchIndex(part, -1)
	if len(matches) == 0 {
		return []string{part}
	}
	var out []string
	pos := 0
	for _, m := range matches {
		sepStart, verbStart := m[0], m[2]
		sep := part[sepStart:verbStart]
		if !allowAnd && !strings.Contains(sep, ",") {
			continue
		}
		if seg := strings.TrimSpace(part[pos:sepStart]); seg != "" {
			out = append(out, seg)
		}
		pos = verbStart
	}
	if seg := strings.TrimSpace(part[pos:]); seg != "" {
		out = append(out, seg)
	}
	if len(out) == 0 {
		return []string{part}
	}
	return out
}

func isQuestionClause(clause string) bool {
	return explanatoryHowToClauseRE.MatchString(clause) || whyOrWhatQuestionRE.MatchString(clause)
}

func stripClausePrefix(clause string) string {
	return strings.TrimSpace(clauseLeadingPrefixRE.ReplaceAllString(strings.TrimSpace(clause), ""))
}

func cleanClauseWord(raw string) string {
	return strings.Trim(raw, `"'`+"`"+`,;!?()[]{}:.`)
}

// clauseHasArtifactWrite reports whether a single clause expresses a required
// filesystem write (either targeting a named path or governing a file/document/
// note/report as direct object or destination) (#326, #327, #334).
func clauseHasArtifactWrite(clause string) bool {
	if optionalWriteClauseRE.MatchString(clause) {
		return false
	}
	body := stripClausePrefix(clause)
	if body == "" || refusedWritePrefixRE.MatchString(body) {
		return false
	}
	if whyOrWhatQuestionRE.MatchString(clause) {
		return false
	}
	if explanatoryHowToClauseRE.MatchString(clause) {
		// Inside a "show me how to ..." clause, only a separate verb with its own
		// direct file target ("... and create ./main.go") is a write request;
		// "... and write to ./out.txt" has no direct object and "... open, edit and
		// save ./main.go" is a coordinated verb list sharing the question's target (#326, #346).
		for _, loc := range questionAndDirectCreateRE.FindAllStringSubmatchIndex(clause, -1) {
			if len(loc) >= 4 && !strings.Contains(clause[:loc[0]], ",") {
				if isLikelyFilePathTarget(clause[loc[2]:loc[3]]) {
					return true
				}
			}
		}
		return false
	}

	return headVerbWritesArtifact(body)
}

func headVerbWritesArtifact(body string) bool {
	tokens := strings.Fields(body)
	if len(tokens) < 2 {
		return false
	}
	verb := cleanClauseWord(tokens[0])
	if _, ok := writeVerbSet[verb]; !ok {
		return false
	}
	// "make sure" is an idiom ("ensure"), never a file-creation instruction (#346).
	if verb == "make" && cleanClauseWord(tokens[1]) == "sure" {
		return false
	}

	// 1. Direct path target immediately after verb (or after "the file"), except for
	// "put" which requires an explicit object AND destination ("Put the results in ./out.csv",
	// never "Put simply, what is a file?") (#340).
	rest := tokens[1:]
	if verb != "put" {
		if isLikelyFilePathTarget(strings.Trim(rest[0], `"'`+"`"+`,;!?()[]{}`)) {
			return true
		}
		if len(rest) >= 3 && cleanClauseWord(rest[0]) == "the" && cleanClauseWord(rest[1]) == "file" &&
			isLikelyFilePathTarget(strings.Trim(rest[2], `"'`+"`"+`,;!?()[]{}`)) {
			return true
		}

		// 2. Direct-object noun phrase: scan tokens after verb until a phrase boundary
		// ("that", "which", "of", "about", "for", "to", "from", ...). Any artifact noun
		// or filename ("Create a report.md summarizing the logs") before a boundary word
		// is the direct object of the write verb (#334, #340).
		for _, tok := range rest {
			w := cleanClauseWord(tok)
			if w == "" {
				continue
			}
			if _, stop := objectPhraseStopWords[w]; stop {
				break
			}
			if isLikelyFilePathTarget(strings.Trim(tok, `"'`+"`"+`,;!?()[]{}`)) {
				return true
			}
			if _, isArtifact := artifactNounSet[w]; isArtifact {
				return true
			}
		}
	}

	// 3. Destination phrase before any relative-clause boundary ("that", "which", ...):
	// e.g. "write the summary to a file", "add a section on testing to README.md",
	// "save as disk_check.sh", "append the results to ./log.txt", "put the results in ./out.csv".
	// Infinitives ("to save a file") are rejected because the word after "to" is a verb.
	// For "put", at least one object word must precede the destination preposition (#340).
	for i := 0; i < len(rest); i++ {
		w := cleanClauseWord(rest[i])
		if _, relStop := relativeClauseStopWords[w]; relStop {
			break
		}
		if _, isPrep := destPrepositions[w]; !isPrep {
			continue
		}
		if verb == "put" && i == 0 {
			continue
		}
		if i+1 >= len(rest) {
			break
		}
		// Reject infinitive "to <verb>" (e.g. "Write a function to save a file").
		if w == "to" {
			nextWord := cleanClauseWord(rest[i+1])
			if _, isVerb := writeVerbSet[nextWord]; isVerb {
				continue
			}
		}
		// Check for a named path directly after the preposition.
		if isLikelyFilePathTarget(strings.Trim(rest[i+1], `"'`+"`"+`,;!?()[]{}`)) {
			return true
		}
		// Check for an artifact noun phrase after the preposition (up to 4 words,
		// stopping at any phrase boundary).
		for j := i + 1; j < len(rest) && j <= i+4; j++ {
			dw := cleanClauseWord(rest[j])
			if dw == "" {
				continue
			}
			if _, stop := objectPhraseStopWords[dw]; stop {
				break
			}
			if _, isArtifact := artifactNounSet[dw]; isArtifact {
				return true
			}
		}
	}
	return false
}

// HasOptionalWriteClause reports whether lower contains an optional file-write
// suggestion ("you may also write it to a file", "optionally save to ...") so
// turn policy can keep write_file available without requiring a write (#327).
func HasOptionalWriteClause(lower string) bool {
	for _, clause := range splitAuthoringClauses(lower) {
		if !optionalWriteClauseRE.MatchString(clause) {
			continue
		}
		cleaned := strings.TrimSpace(optionalWriteClauseRE.ReplaceAllString(clause, ""))
		if headVerbWritesArtifact(stripClausePrefix(cleaned)) {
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

// HasAnyRefusal reports whether lower contains a refusal phrase in any position
// (excluding positive reminders like "don't forget to ..."). When true, turn
// policy does not force RequireArtifactWrite (#348).
func HasAnyRefusal(lower string) bool {
	cleaned := dontForgetToStripRE.ReplaceAllString(strings.ToLower(lower), " ")
	return anyRefusalRE.MatchString(cleaned)
}

func hasSentenceRefusal(sent string) bool {
	if strings.HasPrefix(sent, "don't forget to ") || strings.HasPrefix(sent, "do not forget to ") {
		return false
	}
	if refusedWritePrefixRE.MatchString(sent) {
		return true
	}
	return HasAnyRefusal(sent)
}

// ForbiddenWritePaths returns any filesystem paths that the prompt explicitly
// forbids modifying/editing/deleting/touching, computed directly from raw
// sentences independent of clause splitting (#346, #348).
func ForbiddenWritePaths(prompt string) []string {
	lower := strings.ToLower(prompt)
	m := forbiddenPathsInPrompt(lower)
	if len(m) == 0 && HasAnyRefusal(lower) && !HasPositiveWriteClause(lower) {
		stripped := inlineURLStripPattern.ReplaceAllString(lower, " ")
		for _, tok := range strings.Fields(stripped) {
			cand := strings.TrimRight(strings.Trim(tok, `"'`+"`"+`,;!?()[]{}`), ".:;!?")
			if isLikelyFilePathTarget(cand) {
				if m == nil {
					m = make(map[string]struct{})
				}
				m[cand] = struct{}{}
			}
		}
	}
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for p := range m {
		out = append(out, p)
	}
	return out
}

// forbiddenPathsInPrompt is an independent safety check that does not rely on
// clause splitting: if a sentence contains a refusal (anywhere in the sentence,
// not only at the start), paths inside the refused span cannot become write
// targets in this turn (#346, #348).
func forbiddenPathsInPrompt(lower string) map[string]struct{} {
	stripped := inlineURLStripPattern.ReplaceAllString(strings.ToLower(lower), " ")
	var forbidden map[string]struct{}
	start := 0
	checkSent := func(sent string) {
		sent = strings.TrimSpace(sent)
		if sent == "" || !hasSentenceRefusal(sent) {
			return
		}
		if refusalPivotStartRE.MatchString(sent) {
			// "Never mind the tests, write ./main.go" / "Without asking questions, create ./setup.sh"
			if loc := commaAnyWriteVerbRE.FindStringIndex(sent); loc != nil {
				sent = sent[:loc[0]]
			}
		} else {
			// Take the span starting at the refusal marker (e.g. "Read ./main.go and do not
			// change ./main.go" or "Do not touch ./a.txt, create ./b.txt instead").
			cleanedForIdx := dontForgetToStripRE.ReplaceAllString(sent, strings.Repeat(" ", 14))
			if loc := anyRefusalRE.FindStringIndex(cleanedForIdx); loc != nil {
				prefix := strings.TrimSpace(sent[:loc[0]])
				refSpan := sent[loc[0]:]
				hasPositivePivot := false
				// Stop before a positive contrast pivot (", just <verb>" or ", <writeVerb>"
				// when a different path already appeared before the comma).
				if pLoc := commaJustWriteVerbRE.FindStringIndex(refSpan); pLoc != nil {
					refSpan = refSpan[:pLoc[0]]
					hasPositivePivot = true
				} else if pLoc := commaAnyWriteVerbRE.FindStringIndex(refSpan); pLoc != nil && spanContainsFilePath(refSpan[:pLoc[0]]) {
					refSpan = refSpan[:pLoc[0]]
					hasPositivePivot = true
				}
				if spanContainsFilePath(refSpan) || hasPositivePivot || headVerbWritesArtifact(stripClausePrefix(prefix)) {
					sent = refSpan
				}
			}
		}
		for _, tok := range strings.Fields(sent) {
			cand := strings.TrimRight(strings.Trim(tok, `"'`+"`"+`,;!?()[]{}`), ".:;!?")
			if isLikelyFilePathTarget(cand) {
				if forbidden == nil {
					forbidden = make(map[string]struct{})
				}
				forbidden[cand] = struct{}{}
			}
		}
	}
	for i := 0; i < len(stripped); i++ {
		c := stripped[i]
		isBreak := c == '\n' || c == '?' || c == '!' || c == ';'
		if c == '.' && (i+1 == len(stripped) || stripped[i+1] == ' ' || stripped[i+1] == '\t' || stripped[i+1] == '\n' || stripped[i+1] == '\r') {
			isBreak = true
		}
		if isBreak {
			checkSent(stripped[start:i])
			start = i + 1
		}
	}
	checkSent(stripped[start:])
	return forbidden
}

func spanContainsFilePath(span string) bool {
	for _, tok := range strings.Fields(span) {
		cand := strings.TrimRight(strings.Trim(tok, `"'`+"`"+`,;!?()[]{}`), ".:;!?")
		if isLikelyFilePathTarget(cand) {
			return true
		}
	}
	return false
}

func clauseTargetsOnlyForbiddenPaths(clause string, forbidden map[string]struct{}) bool {
	if len(forbidden) == 0 {
		return false
	}
	foundPath := false
	for _, tok := range strings.Fields(clause) {
		cand := strings.TrimRight(strings.Trim(tok, `"'`+"`"+`,;!?()[]{}`), ".:;!?")
		if !isLikelyFilePathTarget(cand) {
			continue
		}
		foundPath = true
		if _, isForbidden := forbidden[cand]; !isForbidden {
			return false
		}
	}
	return foundPath
}

// HasPositiveWriteClause reports whether lower contains any positive write
// instruction (even if another part of the prompt contains a refusal, e.g.
// "Do not touch ./a.txt, create ./b.txt instead"). Used to keep write_file
// available on mixed refusal+write turns while still forbidding pure-refusal
// turns (#348).
func HasPositiveWriteClause(lower string) bool {
	if strings.TrimSpace(lower) == "" {
		return false
	}
	forbidden := forbiddenPathsInPrompt(lower)
	for _, clause := range splitAuthoringClauses(lower) {
		if clauseHasArtifactWrite(clause) && !clauseTargetsOnlyForbiddenPaths(clause, forbidden) {
			return true
		}
	}
	// Also check post-comma positive pivot in refusal sentences ("Do not touch ./a.txt,
	// create ./b.txt instead", "Do not explain, just write ./main.go", "Never mind the tests, write ./main.go").
	// Do NOT treat a refused verb list ("Do not delete, edit, or move any files") as a positive pivot.
	for _, sent := range splitRawSentences(lower) {
		if !hasSentenceRefusal(sent) {
			continue
		}
		if loc := commaJustWriteVerbRE.FindStringSubmatchIndex(sent); loc != nil {
			tail := strings.TrimSpace(sent[loc[2]:])
			if headVerbWritesArtifact(stripClausePrefix(tail)) && !clauseTargetsOnlyForbiddenPaths(tail, forbidden) {
				return true
			}
		}
		if loc := commaAnyWriteVerbRE.FindStringSubmatchIndex(sent); loc != nil {
			before := sent[:loc[0]]
			tail := strings.TrimSpace(sent[loc[2]:])
			if (refusalPivotStartRE.MatchString(sent) || spanContainsFilePath(before)) &&
				!strings.Contains(tail, " or ") &&
				headVerbWritesArtifact(stripClausePrefix(tail)) &&
				!clauseTargetsOnlyForbiddenPaths(tail, forbidden) {
				return true
			}
		}
		if loc := andJustWriteVerbRE.FindStringSubmatchIndex(sent); loc != nil {
			tail := strings.TrimSpace(sent[loc[2]:])
			if headVerbWritesArtifact(stripClausePrefix(tail)) && !clauseTargetsOnlyForbiddenPaths(tail, forbidden) {
				return true
			}
		}
	}
	return false
}

var andJustWriteVerbRE = regexp.MustCompile(`\band\s+(just\s+` + writeVerbGroup + `\b)`)

func splitRawSentences(lower string) []string {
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
	return sentences
}

func LooksLikeFilesystemAuthoringTurn(lower string) bool {
	if strings.TrimSpace(lower) == "" || HasAnyRefusal(lower) {
		return false
	}
	forbidden := forbiddenPathsInPrompt(lower)
	for _, clause := range splitAuthoringClauses(lower) {
		if clauseHasArtifactWrite(clause) && !clauseTargetsOnlyForbiddenPaths(clause, forbidden) {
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
	// Evaluate per non-refused clause so a refusal like "Do not modify ./main.go."
	// combined with "Create ./config.yaml." never triggers source-code surgery (#334).
	for _, clause := range splitAuthoringClauses(lower) {
		if refusedWritePrefixRE.MatchString(stripClausePrefix(clause)) {
			continue
		}
		if ContainsAnyMarker(clause, actionMarkers) && ContainsAnyMarker(clause, targetMarkers) {
			return true
		}
	}
	return false
}
