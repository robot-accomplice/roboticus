// Code organization: part of package llm, split from exercise.go (~500-line cap).

package llm

import (
	"bytes"
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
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

func extractPrimaryCodeArtifact(content string) extractedCodeArtifact {
	matches := fencedCodeRE.FindAllStringSubmatch(content, -1)
	best := extractedCodeArtifact{}
	for _, match := range matches {
		if len(match) < 3 {
			continue
		}
		code := strings.TrimSpace(match[2])
		if len(code) <= len(best.Code) {
			continue
		}
		best = extractedCodeArtifact{
			Language: strings.ToLower(strings.TrimSpace(match[1])),
			Code:     code,
			Fenced:   true,
		}
	}
	if best.Code != "" {
		return best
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
	populateCodingArtifactEvidence(&evidence, prompt.ScoringContract.ArtifactEvaluator, language, artifact.Code)
	syntaxScore := scoreCodeSyntax(language, artifact.Code)
	semanticScore := scoreCodeSemantics(prompt.ScoringContract.ArtifactEvaluator, language, artifact.Code)
	score := 0.2*extractionScore + 0.35*syntaxScore + 0.45*semanticScore
	if prompt.ScoringContract.ArtifactEvaluator != ArtifactEvaluatorNone {
		score = 0.15*extractionScore + 0.25*syntaxScore + 0.60*semanticScore
	}
	if score > 1 {
		score = 1
	}
	return codingArtifactEvaluation{Score: score, Evidence: evidence}
}

func populateCodingArtifactEvidence(evidence *CodingArtifactEvidence, evaluator ExerciseArtifactEvaluator, language, code string) {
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
		if evaluator == ArtifactEvaluatorReverseString {
			executed, passed := evaluateGoReverseStringIO(src)
			if executed {
				evidence.RuntimeCases = 5
				if passed {
					evidence.RuntimeCheck = ArtifactEvidencePassed
				} else {
					evidence.RuntimeCheck = ArtifactEvidenceFailed
				}
			}
		}
	case "python":
		if pythonArtifactCompiles(code) {
			evidence.SyntaxCheck = ArtifactEvidencePassed
		} else {
			evidence.SyntaxCheck = ArtifactEvidenceFailed
			return
		}
		if evaluator == ArtifactEvaluatorReverseString {
			executed, passed := evaluatePythonReverseStringIO(code)
			if executed {
				evidence.RuntimeCases = 5
				if passed {
					evidence.RuntimeCheck = ArtifactEvidencePassed
				} else {
					evidence.RuntimeCheck = ArtifactEvidenceFailed
				}
			}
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

func scoreCodeSemantics(evaluator ExerciseArtifactEvaluator, language, code string) float64 {
	lower := strings.ToLower(code)
	switch evaluator {
	case ArtifactEvaluatorReverseString:
		switch language {
		case "python":
			executed, passed := evaluatePythonReverseStringIO(code)
			if executed && passed {
				return 1.0
			}
			if executed && !passed {
				return 0.2
			}
			if containsAny(lower, []string{"[::-1]", "reversed(", "join(reversed("}) {
				return 0.75
			}
		case "javascript", "js", "typescript", "ts":
			if containsAny(lower, []string{".split('')", ".split(\"\")", ".reverse()", ".join('')", ".join(\"\")"}) {
				return 1.0
			}
		case "rust":
			if containsAny(lower, []string{"chars().rev().collect()", ".chars()", ".rev()", ".collect()"}) {
				return 1.0
			}
		case "go", "golang":
			return scoreGoReverseStringFunctional(code)
		default:
			if containsAny(lower, []string{"reverse", "rev", "swap"}) {
				return 0.65
			}
		}
		return 0.2
	default:
		if containsAny(lower, []string{"func ", "def ", "function ", "return"}) {
			return 0.7
		}
		return 0.4
	}
}

func scoreGoReverseStringFunctional(code string) float64 {
	src := strings.TrimSpace(code)
	if src == "" {
		return 0
	}
	if !strings.Contains(src, "package ") {
		src = "package main\n\n" + src
	}

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "artifact.go", src, parser.AllErrors)
	if err != nil {
		return 0.1
	}

	executed, passed := evaluateGoReverseStringIO(src)
	if executed && passed {
		return 1.0
	}

	score := 0.0
	if goArtifactTypeChecks(fset, file) {
		score += 0.25
	} else {
		score += 0.05
	}
	if hasStringToStringFunction(file) {
		score += 0.2
	}

	lower := strings.ToLower(src)
	reversalSignals := 0
	if containsAny(lower, []string{"[]rune", "[]byte"}) {
		score += 0.15
		reversalSignals++
	}
	if containsAny(lower, []string{"i < j", "i<j", "len(runes)-1", "len(bytes)-1"}) {
		score += 0.15
		reversalSignals++
	}
	if containsAny(lower, []string{
		"runes[i], runes[j] = runes[j], runes[i]",
		"bytes[i], bytes[j] = bytes[j], bytes[i]",
	}) || hasTupleSwap(file) {
		score += 0.2
		reversalSignals++
	}
	if containsAny(lower, []string{"return string(runes)", "return string(bytes)"}) {
		score += 0.05
	}
	if reversalSignals == 0 && score > 0.35 {
		score = 0.35
	}
	if executed && !passed && score > 0.2 {
		score = 0.2
	}
	if score > 1 {
		return 1
	}
	return score
}

func evaluateGoReverseStringIO(src string) (bool, bool) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "artifact.go", src, parser.AllErrors)
	if err != nil {
		return false, false
	}
	fnName, fnSource, ok := extractGoStringToStringFunction(fset, file)
	if !ok {
		return false, false
	}

	dir, err := os.MkdirTemp("", "roboticus-code-eval-*")
	if err != nil {
		return false, false
	}
	defer func() { _ = os.RemoveAll(dir) }()

	sourcePath := filepath.Join(dir, "artifact_test.go")
	testSource := fmt.Sprintf(`package main

import "testing"

%s

func TestReverseStringContract(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"a", "a"},
		{"ab", "ba"},
		{"robot", "tobor"},
		{"hello world", "dlrow olleh"},
	}
	for _, tc := range cases {
		if got := %s(tc.in); got != tc.want {
			t.Fatalf("%s(%%q) = %%q, want %%q", tc.in, got, tc.want)
		}
	}
}
`, fnSource, fnName, fnName)
	if err := os.WriteFile(sourcePath, []byte(testSource), 0o600); err != nil {
		return false, false
	}

	ctx, cancel := context.WithTimeout(context.Background(), codeArtifactEvalTimeout)
	defer cancel()
	cmd := newCodeArtifactCommand(ctx, dir, "go", "test", ".")
	cmd.Env = append(cmd.Env, "GO111MODULE=off")
	if err := cmd.Run(); err != nil {
		return true, false
	}
	return true, true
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

func extractGoStringToStringFunction(fset *token.FileSet, file *ast.File) (string, string, bool) {
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Name == nil || fn.Type == nil || fn.Body == nil {
			continue
		}
		if !goFuncIsStringToString(fn) {
			continue
		}
		var buf bytes.Buffer
		if err := printer.Fprint(&buf, fset, fn); err != nil {
			continue
		}
		return fn.Name.Name, buf.String(), true
	}
	return "", "", false
}

func evaluatePythonReverseStringIO(code string) (bool, bool) {
	fnSource, fnName, callMode, ok := extractPythonSingleArgFunction(code)
	if !ok {
		return false, false
	}
	if containsAny(strings.ToLower(fnSource), []string{
		"import ", "__", "open(", "exec(", "eval(", "compile(",
		"globals(", "locals(", "subprocess", "os.", "sys.",
	}) {
		return false, false
	}

	dir, err := os.MkdirTemp("", "roboticus-python-eval-*")
	if err != nil {
		return false, false
	}
	defer func() { _ = os.RemoveAll(dir) }()

	sourcePath := filepath.Join(dir, "artifact_eval.py")
	var testSource string
	if callMode == "list_in_place" {
		testSource = fmt.Sprintf(`%s

cases = [
    ("", ""),
    ("a", "a"),
    ("ab", "ba"),
    ("robot", "tobor"),
    ("hello world", "dlrow olleh"),
]
for _inp, _want in cases:
    _arg = list(_inp)
    _ret = %s(_arg)
    if _ret is None:
        _got = "".join(_arg)
    elif isinstance(_ret, list):
        _got = "".join(_ret)
    else:
        _got = _ret
    if _got != _want:
        raise SystemExit(f"%s({_inp!r}) = {_got!r}, want {_want!r}")
`, fnSource, fnName, fnName)
	} else {
		testSource = fmt.Sprintf(`%s

cases = [
    ("", ""),
    ("a", "a"),
    ("ab", "ba"),
    ("robot", "tobor"),
    ("hello world", "dlrow olleh"),
]
for _inp, _want in cases:
    _got = %s(_inp)
    if _got != _want:
        raise SystemExit(f"%s({_inp!r}) = {_got!r}, want {_want!r}")
`, fnSource, fnName, fnName)
	}
	if err := os.WriteFile(sourcePath, []byte(testSource), 0o600); err != nil {
		return false, false
	}

	ctx, cancel := context.WithTimeout(context.Background(), codeArtifactEvalTimeout)
	defer cancel()
	cmd := newCodeArtifactCommand(ctx, dir, "python3", "-I", "-S", sourcePath)
	if err := cmd.Run(); err != nil {
		return true, false
	}
	return true, true
}
