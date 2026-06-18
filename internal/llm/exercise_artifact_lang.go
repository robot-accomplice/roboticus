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
