// Code organization: part of package llm, split from exercise_artifact.go (~500-line cap).

package llm

import (
	"bytes"
	"context"
	"go/ast"
	"go/printer"
	"go/token"
	"go/types"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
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

func extractPythonSingleArgFunction(code string) (string, string, string, bool) {
	lines := strings.Split(strings.TrimSpace(code), "\n")
	start := -1
	name := ""
	callMode := "string_return"
	re := regexp.MustCompile(`^def\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(\s*[A-Za-z_][A-Za-z0-9_]*(?:\s*:\s*[^)]*)?\s*\)\s*(?:->\s*[^:]+)?\s*:`)
	for i, line := range lines {
		match := re.FindStringSubmatch(strings.TrimSpace(line))
		if len(match) == 2 {
			start = i
			name = match[1]
			defLower := strings.ToLower(line)
			if strings.Contains(defLower, "list") || strings.Contains(defLower, "none") {
				callMode = "list_in_place"
			}
			break
		}
	}
	if start < 0 {
		return "", "", "", false
	}

	block := []string{strings.TrimRight(lines[start], " \t")}
	for _, line := range lines[start+1:] {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			block = append(block, "")
			continue
		}
		if !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") {
			break
		}
		block = append(block, strings.TrimRight(line, " \t"))
	}
	if len(block) < 2 {
		return "", "", "", false
	}
	return strings.Join(block, "\n"), name, callMode, true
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

func hasStringToStringFunction(file *ast.File) bool {
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if ok && goFuncIsStringToString(fn) {
			return true
		}
	}
	return false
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

func hasTupleSwap(file *ast.File) bool {
	found := false
	ast.Inspect(file, func(node ast.Node) bool {
		assign, ok := node.(*ast.AssignStmt)
		if !ok || len(assign.Lhs) != 2 || len(assign.Rhs) != 2 {
			return true
		}
		leftA, leftAOK := assign.Lhs[0].(*ast.IndexExpr)
		leftB, leftBOK := assign.Lhs[1].(*ast.IndexExpr)
		rightA, rightAOK := assign.Rhs[0].(*ast.IndexExpr)
		rightB, rightBOK := assign.Rhs[1].(*ast.IndexExpr)
		if !leftAOK || !leftBOK || !rightAOK || !rightBOK {
			return true
		}
		if astExprString(leftA.X) == astExprString(rightB.X) &&
			astExprString(leftB.X) == astExprString(rightA.X) &&
			astExprString(leftA.Index) == astExprString(rightB.Index) &&
			astExprString(leftB.Index) == astExprString(rightA.Index) {
			found = true
			return false
		}
		return true
	})
	return found
}

func astExprString(expr ast.Expr) string {
	var buf bytes.Buffer
	_ = printer.Fprint(&buf, token.NewFileSet(), expr)
	return buf.String()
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
