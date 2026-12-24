package turntext

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestNoWriteIntentOrRefusalWordLists_356 enforces #356 and
// semantic-correction-over-lexical-matching: no fixed word list or phrase
// expression in turntext or turnpolicy may decide write intent, refusal, or
// forbidden files.
func TestNoWriteIntentOrRefusalWordLists_356(t *testing.T) {
	forbiddenIdentifiers := map[string]bool{
		"writeVerbGroup":                   true,
		"writeVerbSet":                     true,
		"artifactNounSet":                  true,
		"fileChangeVerbGroup":              true,
		"refusedFileChangeRE":              true,
		"refusedWritePrefixRE":             true,
		"anyRefusalRE":                     true,
		"exceptClauseRE":                   true,
		"blanketRefusalObjRE":              true,
		"descriptiveStatementRE":           true,
		"politeRequestPrefixRE":            true,
		"LooksLikeFilesystemAuthoringTurn": true,
		"HasAnyRefusal":                    true,
		"HasPositiveWriteClause":           true,
		"ForbidsAllArtifactWrites":         true,
		"ForbiddenWritePaths":              true,
		"ForbidArtifactWrite":              true,
	}

	// Substrings that only appear in prose-refusal or write-verb alternation regexes.
	forbiddenRegexFragments := []string{
		"do\\s+not|don't",
		"must\\s+not|mustn't",
		"create|write|save",
		"change|changing",
		"edit|editing",
		"modify|modifying",
	}

	dirs := []string{
		".",
		filepath.Join("..", "turnpolicy"),
	}
	fset := token.NewFileSet()
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("read %s: %v", dir, err)
		}
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			full := filepath.Join(dir, name)
			f, err := parser.ParseFile(fset, full, nil, 0)
			if err != nil {
				t.Fatalf("parse %s: %v", full, err)
			}
			ast.Inspect(f, func(n ast.Node) bool {
				switch node := n.(type) {
				case *ast.Ident:
					if forbiddenIdentifiers[node.Name] {
						t.Errorf("%s: forbidden write-intent/refusal word-list identifier %q returned (#356)", full, node.Name)
					}
				case *ast.BasicLit:
					if node.Kind == token.STRING {
						lower := strings.ToLower(node.Value)
						for _, frag := range forbiddenRegexFragments {
							if strings.Contains(lower, frag) {
								t.Errorf("%s: forbidden write-intent/refusal phrase regex fragment %q returned (#356)", full, frag)
							}
						}
					}
				}
				return true
			})
		}
	}
}
