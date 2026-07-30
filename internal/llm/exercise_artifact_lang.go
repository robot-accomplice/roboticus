// Code organization: part of package llm, split from exercise_artifact.go (~500-line cap).

package llm

import (
	"context"
	"go/ast"
	"go/token"
	"go/types"
	"os"
	"os/exec"
	"path/filepath"
)

func pythonArtifactCompiles(code string) bool {
	dir, err := os.MkdirTemp("", "roboticus-python-compile-*")
	if err != nil {
		return false
	}
	defer func() { _ = os.RemoveAll(dir) }()

	sourcePath := filepath.Join(dir, "artifact.py")
	if err := os.WriteFile(sourcePath, []byte(code), 0o600); err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), codeArtifactEvalTimeout)
	defer cancel()
	cmd := newCodeArtifactCommand(ctx, dir, "python3", "-I", "-S", "-m", "py_compile", sourcePath)
	return cmd.Run() == nil
}

// codeArtifactToolAvailable reports whether an external grading tool can actually be executed.
//
// THE DEFECT THIS CLOSES: every axis decided its verdict with `cmd.Run() == nil`, which cannot
// distinguish a genuine non-zero exit from exec.ErrNotFound. roboticus ships as a binary and the Go
// SDK is not a stated runtime dependency, so on any host without `go` the compile axis returned
// false, the score was gated to 0.00, and the rationale positively asserted "artifact does NOT
// compile" -- a fabricated accusation against the model for the absence of a toolchain on the
// grader's machine. Worse, that 0.00 was classed a quality failure, so it averaged into the
// scorecard and fed the router priors.
//
// Checked with LookPath against the same PATH codeArtifactCommandEnv hands the child, so the answer
// describes the environment the tool would actually run in.
func codeArtifactToolAvailable(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

func newCodeArtifactCommand(ctx context.Context, dir, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = codeArtifactCommandEnv(dir)
	return cmd
}

func codeArtifactCommandEnv(dir string) []string {
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + dir,
		"USERPROFILE=" + dir,
		"TMPDIR=" + dir,
		"TMP=" + dir,
		"TEMP=" + dir,
		"GOCACHE=" + sharedCodeArtifactGoCache(dir),
		"GOENV=off",
		"GOTOOLCHAIN=local",
		"PYTHONNOUSERSITE=1",
		"PYTHONSAFEPATH=1",
	}
	return env
}

func goArtifactTypeChecks(fset *token.FileSet, file *ast.File) bool {
	var typeErr error
	conf := types.Config{
		Error: func(err error) {
			if typeErr == nil {
				typeErr = err
			}
		},
	}
	_, err := conf.Check("artifact", fset, []*ast.File{file}, nil)
	return err == nil && typeErr == nil
}

func goFuncIsStringToString(fn *ast.FuncDecl) bool {
	if fn == nil || fn.Type == nil || fn.Type.Params == nil || fn.Type.Results == nil {
		return false
	}
	if len(fn.Type.Params.List) != 1 || len(fn.Type.Results.List) != 1 {
		return false
	}
	param, ok := fn.Type.Params.List[0].Type.(*ast.Ident)
	if !ok || param.Name != "string" {
		return false
	}
	result, ok := fn.Type.Results.List[0].Type.(*ast.Ident)
	return ok && result.Name == "string"
}

func balancedDelimiters(code string) bool {
	pairs := map[rune]rune{')': '(', ']': '[', '}': '{'}
	stack := make([]rune, 0, len(code))
	for _, ch := range code {
		switch ch {
		case '(', '[', '{':
			stack = append(stack, ch)
		case ')', ']', '}':
			if len(stack) == 0 || stack[len(stack)-1] != pairs[ch] {
				return false
			}
			stack = stack[:len(stack)-1]
		}
	}
	return len(stack) == 0
}

// scoreLengthAdequacy scores response length relative to complexity expectations.
