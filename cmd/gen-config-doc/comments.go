package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
)

// fieldComment is the harvested documentation + source anchor for one struct field.
type fieldComment struct {
	doc  string // combined block (.Doc) + trailing inline (.Comment), cleaned
	file string // base filename of the declaration
	line int    // 1-based line of the field declaration
}

// structComments maps StructTypeName -> GoFieldName -> its harvested comment/anchor.
type structComments map[string]map[string]fieldComment

// harvestComments parses every .go file in dir (non-recursive; internal/core is flat) and
// collects, for each struct type, each field's doc comment (block .Doc preferred, else trailing
// .Comment) and its declaration file:line. This is how the generated doc gets its Purpose text
// and source anchors — the field doc-comment is the single source of truth (KOP-92 (#325)).
func harvestComments(dir string) (structComments, error) {
	fset := token.NewFileSet()
	// parser.ParseDir is deprecated because it associates files with packages WITHOUT considering
	// build tags. Walking the directory and parsing each file directly avoids the deprecated call
	// and is what this harvester wants anyway: it reads doc comments off struct fields, so it needs
	// every config source file in the directory, not a package-correct grouping of them.
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	files := make([]*ast.File, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, perr := parser.ParseFile(fset, filepath.Join(dir, name), nil, parser.ParseComments)
		if perr != nil {
			return nil, perr
		}
		files = append(files, f)
	}
	out := structComments{}
	{
		for _, file := range files {
			ast.Inspect(file, func(n ast.Node) bool {
				ts, ok := n.(*ast.TypeSpec)
				if !ok {
					return true
				}
				st, ok := ts.Type.(*ast.StructType)
				if !ok || st.Fields == nil {
					return true
				}
				fields := map[string]fieldComment{}
				// The struct's own decl anchor is stored under the empty key, for the
				// section header (e.g. "AgentConfig (`config_types.go:95`)").
				spos := fset.Position(ts.Pos())
				fields[""] = fieldComment{doc: commentText(ts.Doc), file: filepath.Base(spos.Filename), line: spos.Line}
				for _, f := range st.Fields.List {
					if len(f.Names) == 0 {
						continue // embedded field
					}
					blockDoc := commentText(f.Doc)
					inlineDoc := commentText(f.Comment)
					pos := fset.Position(f.Pos())
					for _, name := range f.Names {
						// A PRECEDING block comment belongs to this field only if it follows Go doc
						// convention and starts with the field name. The AST attaches any preceding
						// comment to the next field, so a tombstone/divider about something else
						// (e.g. "APIKeyEnv removed -- keys must come from the keystore", which sits
						// above ChatPath) would otherwise be emitted as THIS field's purpose --
						// wrong self-knowledge, which is worse than none (KOP-92 (#325)). Fall back to the
						// trailing inline comment, else empty.
						doc := blockDoc
						if doc != "" && !docLeadsWithField(doc, name.Name) {
							// Rejected: report it rather than dropping silently. This is usually a
							// GROUP comment documenting several sibling fields (the AST attaches it
							// to the first) or a tombstone about a removed field; either way the
							// field needs its own doc-comment, and a silent gap would hide that.
							fmt.Fprintf(os.Stderr,
								"gen-config-doc: %s:%d %s: ignoring preceding comment that does not lead with the field name (%.60q); give this field its own doc-comment\n",
								filepath.Base(pos.Filename), pos.Line, name.Name, doc)
							doc = ""
						}
						if doc == "" {
							doc = inlineDoc
						}
						fields[name.Name] = fieldComment{doc: doc, file: filepath.Base(pos.Filename), line: pos.Line}
					}
				}
				out[ts.Name.Name] = fields
				return true
			})
		}
	}
	return out, nil
}

// docLeadsWithField reports whether a doc comment follows Go convention by leading with THIS
// field's name as a whole word. A bare strings.HasPrefix would also accept a comment about a
// different identifier that merely starts with the same characters (e.g. a "WorkingBudgetPct ..."
// note sitting above a field named WorkingBudget), which would emit wrong self-knowledge — so the
// next rune must be a non-identifier character.
func docLeadsWithField(doc, fieldName string) bool {
	if !strings.HasPrefix(doc, fieldName) {
		return false
	}
	rest := doc[len(fieldName):]
	if rest == "" {
		return true
	}
	r := rune(rest[0])
	return r != '_' && (r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z')
}

// commentText flattens a comment group to a single trimmed line (markdown-table safe: newlines
// and pipes collapsed) so it fits one table cell.
func commentText(g *ast.CommentGroup) string {
	if g == nil {
		return ""
	}
	text := strings.TrimSpace(g.Text()) // Text() strips // and /* */ markers
	text = strings.ReplaceAll(text, "\n", " ")
	text = strings.ReplaceAll(text, "|", "\\|")
	return strings.Join(strings.Fields(text), " ")
}
