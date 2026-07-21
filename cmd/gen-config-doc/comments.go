package main

import (
	"go/ast"
	"go/parser"
	"go/token"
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
// and source anchors — the field doc-comment is the single source of truth (#325).
func harvestComments(dir string) (structComments, error) {
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, dir, nil, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	out := structComments{}
	for _, pkg := range pkgs {
		for _, file := range pkg.Files {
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
					doc := commentText(f.Doc)
					if doc == "" {
						doc = commentText(f.Comment)
					}
					pos := fset.Position(f.Pos())
					fc := fieldComment{doc: doc, file: filepath.Base(pos.Filename), line: pos.Line}
					for _, name := range f.Names {
						fields[name.Name] = fc
					}
				}
				out[ts.Name.Name] = fields
				return true
			})
		}
	}
	return out, nil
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
