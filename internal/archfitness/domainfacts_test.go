package archfitness

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// KOP-207: domain-fact ownership ratchets.
// Each ratchet guards a load-bearing domain fact that previously drifted across
// copies so a new copy outside its owning package fails CI immediately.

var (
	retentionDeleteLiteralRE = regexp.MustCompile(`(?i)DELETE\s+FROM\s+[a-z0-9_]+[^\n]*datetime\(\s*'now'\s*,\s*'-\d+\s+days?'`)
	pathAliasLiterals        = []string{`"file_path"`, `"target_path"`, `"filepath"`, `"note_path"`}
)

func checkDomainFactOwnership(root string) ([]string, error) {
	var violations []string
	for _, top := range []string{"internal", "cmd"} {
		base := filepath.Join(root, top)
		if _, statErr := os.Stat(base); os.IsNotExist(statErr) {
			continue
		}
		err := filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "testdata" || d.Name() == "node_modules" || d.Name() == ".git" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			raw, rerr := os.ReadFile(path)
			if rerr != nil {
				return rerr
			}
			src := string(raw)
			rel, rerr := filepath.Rel(root, path)
			if rerr != nil {
				rel = path
			}
			relSlash := filepath.ToSlash(rel)

			// 1. Path argument aliases are owned by internal/pathargs.
			if !strings.HasPrefix(relSlash, "internal/pathargs/") {
				hits := 0
				for _, lit := range pathAliasLiterals {
					if strings.Contains(src, lit) {
						hits++
					}
				}
				if hits >= 3 {
					violations = append(violations, fmt.Sprintf("%s: duplicates path-argument alias list (%d aliases); import internal/pathargs instead (KOP-207)", relSlash, hits))
				}
			}

			// 2. Hardcoded SQL retention DELETE windows are owned by core.RetentionConfig + internal/db.
			if !strings.HasPrefix(relSlash, "internal/db/") && retentionDeleteLiteralRE.MatchString(src) {
				violations = append(violations, fmt.Sprintf("%s: hardcodes a SQL DELETE retention day literal; use core.RetentionConfig + internal/db instead (KOP-207)", relSlash))
			}

			// 3. Thinking-budget message literal is owned by internal/llm/final_reply_gate.go.
			if relSlash != "internal/llm/final_reply_gate.go" && strings.Contains(src, "You have reached your thinking budget.") {
				violations = append(violations, fmt.Sprintf("%s: duplicates ThinkingBudgetMessage literal; reference llm.ThinkingBudgetMessage instead (KOP-207)", relSlash))
			}

			// 4. Promise-only / empty-fence detectors are owned by internal/llm/promise_reply.go.
			if relSlash != "internal/llm/promise_reply.go" {
				if strings.Contains(src, "func IsPromiseOnlyReply(") || strings.Contains(src, "func StripEmptyCodeFences(") {
					violations = append(violations, fmt.Sprintf("%s: re-defines promise/fence reply detector; use internal/llm instead (KOP-207)", relSlash))
				}
			}

			return nil
		})
		if err != nil {
			return violations, err
		}
	}
	return violations, nil
}

func TestDomainFactOwnership(t *testing.T) {
	violations, err := checkDomainFactOwnership(repoRoot())
	if err != nil {
		t.Fatalf("walk repo: %v", err)
	}
	if len(violations) > 0 {
		t.Fatalf("domain-fact ownership violations (KOP-207):\n  %s", strings.Join(violations, "\n  "))
	}
}

// TestDomainFactOwnership_RatchetDetects proves every KOP-207 ratchet fails
// on a synthetic violating file outside its owning package.
func TestDomainFactOwnership_RatchetDetects(t *testing.T) {
	cases := []struct {
		name     string
		relPath  string
		source   string
		wantText string
	}{
		{
			name:     "duplicate path alias list",
			relPath:  "internal/other/bad_aliases.go",
			source:   "package other\nvar aliases = []string{\"file_path\", \"target_path\", \"filepath\"}\n",
			wantText: "duplicates path-argument alias list",
		},
		{
			name:     "hardcoded SQL retention delete window",
			relPath:  "internal/other/bad_prune.go",
			source:   "package other\nconst q = \"DELETE FROM turns WHERE created_at < datetime('now', '-30 days')\"\n",
			wantText: "hardcodes a SQL DELETE retention day literal",
		},
		{
			name:     "duplicate thinking-budget message literal",
			relPath:  "internal/other/bad_budget.go",
			source:   "package other\nconst msg = \"You have reached your thinking budget. Stop reasoning now.\"\n",
			wantText: "duplicates ThinkingBudgetMessage literal",
		},
		{
			name:     "duplicate IsPromiseOnlyReply definition",
			relPath:  "internal/other/bad_promise.go",
			source:   "package other\nfunc IsPromiseOnlyReply(s string) bool { return false }\n",
			wantText: "re-defines promise/fence reply detector",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			full := filepath.Join(root, filepath.FromSlash(tc.relPath))
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatalf("mkdir: %v", err)
			}
			if err := os.WriteFile(full, []byte(tc.source), 0o600); err != nil {
				t.Fatalf("write: %v", err)
			}
			violations, err := checkDomainFactOwnership(root)
			if err != nil {
				t.Fatalf("check error: %v", err)
			}
			if len(violations) != 1 || !strings.Contains(violations[0], tc.wantText) {
				t.Fatalf("violations = %v, want single match containing %q", violations, tc.wantText)
			}
		})
	}
}
