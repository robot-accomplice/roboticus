// Code organization: part of package llm, split from exercise.go (~500-line cap).

package llm

import (
	"context"
	"encoding/json"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

type extractedCodeArtifact struct {
	Language string
	Code     string
	Fenced   bool
}

var fencedCodeRE = regexp.MustCompile("(?s)```([A-Za-z0-9_+-]*)\\s*\\n(.*?)```")

// codeArtifactEvalTimeout bounds each artifact subprocess (go vet / go test /
// py_compile). 60s, not 10s: a COLD Go build cache costs ~4.3s of CPU for a
// trivial `go vet .` (measured), and 2-core CI runners pay that serially —
// the 10s budget made the evaluator measure runner speed instead of artifact
// quality (scores collapsed to 0.52 on ubuntu/windows CI while fast M-series
// hosts passed). The shared evaluator cache below makes warm runs sub-second;
// the budget only has to absorb the one-time cold compile on slow hosts.
const codeArtifactEvalTimeout = 60 * time.Second

// codeArtifactSharedGoCache is a process-lifetime GOCACHE shared by all
// artifact evaluations, so the Go standard library is compiled once per test
// process instead of once per evaluation. The cache is content-addressed, so
// sharing it across evaluated artifacts is safe; the rest of the subprocess
// env (HOME, TMPDIR, GOENV) stays scrubbed per evaluation.
var (
	codeArtifactGoCacheOnce sync.Once
	codeArtifactGoCacheDir  string
)

func sharedCodeArtifactGoCache(evalDir string) string {
	codeArtifactGoCacheOnce.Do(func() {
		if dir, err := os.MkdirTemp("", "roboticus-artifact-gocache-"); err == nil {
			codeArtifactGoCacheDir = dir
		}
	})
	if codeArtifactGoCacheDir != "" {
		return codeArtifactGoCacheDir
	}
	return filepath.Join(evalDir, "go-build-cache")
}

// writtenArtifactContentRE captures the JSON string value of a "content" field
// as emitted by the write_file / artifact_write tool result. An agentic model
// answers a "write a function" prompt by WRITING A FILE via its tools, so the
// real source lives here (JSON-escaped), not in a fenced prose block.
var writtenArtifactContentRE = regexp.MustCompile(`"content"\s*:\s*"((?:\\.|[^"\\])*)"`)

// extractWrittenArtifact recovers code the model produced via a file-writing
// tool. Without this, a correct solution written to disk scores 0: the fenced
// scan finds nothing and the bare-content heuristic feeds the escaped JSON
// envelope to the compiler, which fails. Each "content" value is JSON-unescaped
// and kept only if it looks like source (guards against read_file of prose).
func extractWrittenArtifact(content string) extractedCodeArtifact {
	best := extractedCodeArtifact{}
	for _, m := range writtenArtifactContentRE.FindAllStringSubmatch(content, -1) {
		if len(m) < 2 {
			continue
		}
		var decoded string
		if err := json.Unmarshal([]byte(`"`+m[1]+`"`), &decoded); err != nil {
			continue
		}
		decoded = strings.TrimSpace(decoded)
		lower := strings.ToLower(decoded)
		if !containsAny(lower, []string{"package ", "func ", "def ", "function ", "class "}) {
			continue
		}
		if len(decoded) <= len(best.Code) {
			continue
		}
		best = extractedCodeArtifact{Code: decoded}
	}
	return best
}

// codeLangTags are fenced-block info-string languages that mark a block as
// source, so a code block is preferred over a longer non-code block.
var codeLangTags = map[string]bool{
	"go": true, "golang": true, "python": true, "py": true, "rust": true, "rs": true,
	"javascript": true, "js": true, "typescript": true, "ts": true, "java": true,
	"c": true, "cpp": true, "c++": true, "cs": true, "ruby": true, "rb": true,
}

// fencedBlockLooksLikeCode filters out the fenced OUTPUT/example blocks a model
// commonly emits alongside its code ("ok Foo(x) = y ..."). The old longest-block
// rule let such a block — often LONGER than the code — win and be graded as
// source, failing correct solutions. A block counts as code if it has a code
// language tag or contains a definition keyword.
func fencedBlockLooksLikeCode(lang, code string) bool {
	if codeLangTags[lang] {
		return true
	}
	return containsAny(strings.ToLower(code), []string{"func ", "package ", "def ", "class ", "function "})
}

// codingArtifactContent chooses the surface the coding grader should read: the
// chat content when it already carries an extractable code artifact, otherwise
// the writtenArtifact (code the model delivered to a file via a tool call,
// recovered from the ledger). This is the Go-side twin of the adversarial
// must_contain fix: grade the delivered artifact across chat OR written file,
// not the chat surface alone. Returns chat content untouched when it has code,
// so a chat-delivered solution is never overridden by a file fallback.
func codingArtifactContent(content, writtenArtifact string) string {
	if strings.TrimSpace(writtenArtifact) == "" {
		return content
	}
	// Chat is authoritative only when it INLINES real code — a fenced code block
	// (extractPrimaryCodeArtifact sets Fenced only for a block that passes
	// fencedBlockLooksLikeCode). Gating on .Code instead would treat any prose
	// mentioning a code keyword ("The function works, all tests pass") as
	// chat-has-code and skip the file — the defect-#3 false-fail for the common
	// class of keyword-bearing file-delivery summaries (caught by antagonistic
	// review of 7aa62394). The bare-content extractor stays load-bearing for
	// grading the raw written artifact below; only this gate changes.
	if extractPrimaryCodeArtifact(content).Fenced {
		return content
	}
	return writtenArtifact
}

func extractPrimaryCodeArtifact(content string) extractedCodeArtifact {
	matches := fencedCodeRE.FindAllStringSubmatch(content, -1)
	best := extractedCodeArtifact{}
	for _, match := range matches {
		if len(match) < 3 {
			continue
		}
		code := strings.TrimSpace(match[2])
		lang := strings.ToLower(strings.TrimSpace(match[1]))
		if !fencedBlockLooksLikeCode(lang, code) {
			continue
		}
		if len(code) <= len(best.Code) {
			continue
		}
		best = extractedCodeArtifact{Language: lang, Code: code, Fenced: true}
	}
	if best.Code != "" {
		return best
	}
	// Code written to a file via tools (before the bare-content heuristic, which
	// would otherwise grab the whole escaped tool-result JSON and never compile).
	if written := extractWrittenArtifact(content); written.Code != "" {
		return written
	}
	lower := strings.ToLower(content)
	if containsAny(lower, []string{"func ", "def ", "function ", "=>", "class ", "package "}) {
		return extractedCodeArtifact{Code: strings.TrimSpace(content)}
	}
	return extractedCodeArtifact{}
}

func evaluateCodingArtifact(prompt ExercisePrompt, content string) codingArtifactEvaluation {
	artifact := extractPrimaryCodeArtifact(content)
	evidence := CodingArtifactEvidence{
		Evaluator: string(prompt.ScoringContract.ArtifactEvaluator),
	}
	if artifact.Code == "" {
		return codingArtifactEvaluation{Score: 0.1, Evidence: evidence}
	}
	language := strings.TrimSpace(strings.ToLower(artifact.Language))
	if language == "" {
		language = strings.TrimSpace(strings.ToLower(prompt.ScoringContract.ArtifactLanguageHint))
	}
	evidence.ArtifactFound = true
	evidence.Language = language
	evidence.Fenced = artifact.Fenced
	extractionScore := 0.75
	if artifact.Fenced {
		extractionScore = 1.0
	}
	populateCodingArtifactEvidence(&evidence, language, artifact.Code)
	syntaxScore := scoreCodeSyntax(language, artifact.Code)
	semanticScore := scoreCodeSemantics(language, artifact.Code)
	score := 0.2*extractionScore + 0.35*syntaxScore + 0.45*semanticScore
	if score > 1 {
		score = 1
	}
	return codingArtifactEvaluation{Score: score, Evidence: evidence}
}

func populateCodingArtifactEvidence(evidence *CodingArtifactEvidence, language, code string) {
	if evidence == nil {
		return
	}
	evidence.SyntaxCheck = ArtifactEvidenceSkipped
	evidence.TypeCheck = ArtifactEvidenceSkipped
	evidence.VetCheck = ArtifactEvidenceSkipped
	evidence.RuntimeCheck = ArtifactEvidenceSkipped
	code = strings.TrimSpace(code)
	if code == "" {
		return
	}
	switch language {
	case "go", "golang":
		src := code
		if !strings.Contains(src, "package ") {
			src = "package main\n\n" + src
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, "artifact.go", src, parser.AllErrors)
		if err != nil {
			evidence.SyntaxCheck = ArtifactEvidenceFailed
			evidence.TypeCheck = ArtifactEvidenceSkipped
			evidence.VetCheck = ArtifactEvidenceSkipped
			return
		}
		evidence.SyntaxCheck = ArtifactEvidencePassed
		if goArtifactTypeChecks(fset, file) {
			evidence.TypeCheck = ArtifactEvidencePassed
		} else {
			evidence.TypeCheck = ArtifactEvidenceFailed
		}
		if runGoVetOnArtifact(src) {
			evidence.VetCheck = ArtifactEvidencePassed
		} else {
			evidence.VetCheck = ArtifactEvidenceFailed
		}
	case "python":
		if pythonArtifactCompiles(code) {
			evidence.SyntaxCheck = ArtifactEvidencePassed
		} else {
			evidence.SyntaxCheck = ArtifactEvidenceFailed
			return
		}
	default:
		if scoreCodeSyntax(language, code) >= 0.8 {
			evidence.SyntaxCheck = ArtifactEvidencePassed
		} else {
			evidence.SyntaxCheck = ArtifactEvidenceFailed
		}
	}
}

func scoreCodeSyntax(language, code string) float64 {
	code = strings.TrimSpace(code)
	if code == "" {
		return 0
	}
	switch language {
	case "go", "golang":
		src := code
		if !strings.Contains(src, "package ") {
			src = "package main\n\n" + src
		}
		if _, err := parser.ParseFile(token.NewFileSet(), "artifact.go", src, parser.AllErrors); err == nil {
			return 1.0
		}
		return 0.2
	default:
		score := 0.35
		if balancedDelimiters(code) {
			score += 0.25
		}
		if containsAny(strings.ToLower(code), []string{"return", "func ", "def ", "function ", "=>", "for ", "if "}) {
			score += 0.2
		}
		if strings.Contains(code, "\n") {
			score += 0.2
		}
		if score > 1 {
			return 1
		}
		return score
	}
}

// scoreCodeSemantics is the GENERIC (assignment-free) semantic credit for a
// code-required artifact that does not name a CodingAssignmentID. The per-task
// reverse_string heuristic was RETIRED in v1.3.0; execution-grounded grading now
// happens only via RunCodingBenchmark for rows that name an assignment.
func scoreCodeSemantics(language, code string) float64 {
	_ = language
	lower := strings.ToLower(code)
	if containsAny(lower, []string{"func ", "def ", "function ", "return"}) {
		return 0.7
	}
	return 0.4
}

func runGoVetOnArtifact(src string) bool {
	dir, err := os.MkdirTemp("", "roboticus-go-vet-*")
	if err != nil {
		return false
	}
	defer func() { _ = os.RemoveAll(dir) }()

	sourcePath := filepath.Join(dir, "artifact.go")
	if err := os.WriteFile(sourcePath, []byte(src), 0o600); err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), codeArtifactEvalTimeout)
	defer cancel()
	cmd := newCodeArtifactCommand(ctx, dir, "go", "vet", ".")
	cmd.Env = append(cmd.Env, "GO111MODULE=off")
	return cmd.Run() == nil
}
