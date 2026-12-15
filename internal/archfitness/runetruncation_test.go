// The mid-rune truncation gate (KOP-142 (#378), audit M2). It uses go/types, so a slice is
// judged by the TYPE of what it slices and by where its bound comes from, not by how the
// source spells it.
package archfitness

import (
	"go/ast"
	"go/token"
	"go/types"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// asciiByConstruction lists string prefix slices whose VALUE is ASCII by construction, so any
// byte bound is a rune boundary. Keyed by "<file>|<slice expression>" so a line move does not
// break it. Each entry says why the value is ASCII; "probably fine" is what this gate stops.
var asciiByConstruction = map[string]string{
	// Hex by construction.
	"internal/api/routes/interview.go|db.NewID()[:12]":                                                     "db.NewID is 32 hex characters",
	"internal/daemon/tool_overflow_parker.go|fmt.Sprintf(\"sha:%x\", sha256.Sum256([]byte(content)))[:20]": "%x of a digest is hex",

	// Cut at the index of an ASCII byte found by a helper the gate cannot follow. Every byte of a
	// multi-byte rune is >= 0x80, so an ASCII byte is always a rune boundary.
	"internal/agent/loop_control_sentinels.go|content[:start]": "start is strings.Index of the ASCII sentinel, via continueSentinelSpan",
	"internal/core/toml_surgical_edit.go|s[:i]":                "i is the index of an ASCII '#'",
	"internal/ical/parse.go|line[:colon]":                      "colon is the index of an ASCII ':' (unquotedColon)",
	"internal/ical/partstat.go|line[:colon]":                   "colon is the index of an ASCII ':' (unquotedColon)",
	"internal/llm/tool_parsing.go|head[:start]":                "start is the index of an ASCII '{' (lastInvocationObjectStart)",
	"internal/pipeline/posturn/post_turn_chunk.go|remaining[:cutPoint]": "findSentenceBoundary returns a cut after an ASCII terminator, " +
		"at ASCII space, or textutil.TruncateBytes",

	// Compared, never kept: a cut that splits a rune cannot equal the ASCII it is compared with.
	"internal/ical/parse.go|value[:7]":        "compared with \"mailto:\" by strings.EqualFold",
	"internal/schedule/scheduler.go|rest[:2]": "parsed by strconv.Atoi, which rejects a split rune",

	// The TUI cursor is a byte offset that every edit moves by a whole rune
	// (TestHandleKey_EditsMultiByteText).
	"internal/tui/app.go|m.input[:m.cursor]":        "cursor stays on a rune boundary",
	"internal/tui/app.go|m.input[:m.cursor - size]": "size is the width of the rune before the cursor",
	"internal/tui/app.go|inputContent[:m.cursor]":   "cursor stays on a rune boundary",
}

// TestNoMidRuneTruncation fails on any `s[:n]` where s is a string and n is a BUDGET rather than a
// LOCATED position.
//
// WHY: slicing a string at a byte budget splits a multi-byte rune whenever the budget lands inside
// one. json.Marshal does not error on the result; it writes U+FFFD, so the corruption is stored and
// the original byte is lost with nothing reporting it. It fires only on some inputs (a 120-byte
// budget cuts pure emoji and pure CJK cleanly, mixed text not), so it reads as flakiness. It was
// fixed site by site five times while other sites kept it; the previous gate matched only the
// `s[:n] + "..."` spelling and saw a name as a string only when a `string` parameter declared it,
// so at least nine budget cuts passed it.
//
// A slice passed straight to strings.ToValidUTF8 is safe: a split rune is dropped there.
//
// A bound is LOCATED, and safe, when every value it can hold is a rune boundary: a result of a
// strings/bytes Index or LastIndex function or a regexp Find...Index, a range index over a string,
// or a len() of a string, plus or minus a constant; or a variable walked back to a rune start by
// `for x > 0 && !utf8.RuneStart(s[x]) { x-- }`. Use textutil.TruncateBytes for a budget.
func TestNoMidRuneTruncation(t *testing.T) {
	pkgs := loadTyped(t)
	var found []string
	used := map[string]bool{}
	for _, p := range pkgs {
		for _, f := range p.Syntax {
			file := p.Fset.Position(f.Pos()).Filename
			root, _ := filepath.Abs(repoRoot())
			rel, err := filepath.Rel(root, file)
			if err != nil {
				rel = file
			}
			for _, decl := range f.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Body == nil {
					continue
				}
				repaired := validUTF8Args(p.TypesInfo, fn.Body)
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					se, ok := n.(*ast.SliceExpr)
					if !ok || se.High == nil || !isZeroOrNil(p.TypesInfo, se.Low) || !isString(p.TypesInfo, se.X) {
						return true
					}
					if repaired[se] || asciiEncoding(p.TypesInfo, se.X) || located(p.TypesInfo, fn.Body, se.High) {
						return true
					}
					key := filepath.ToSlash(rel) + "|" + types.ExprString(se)
					if _, ok := asciiByConstruction[key]; ok {
						used[key] = true
						return true
					}
					found = append(found, p.Fset.Position(se.Pos()).String()+"  "+key)
					return true
				})
			}
		}
	}
	for key := range asciiByConstruction {
		if !used[key] {
			// A stale entry would silently allow the next slice written with the same text.
			found = append(found, "stale asciiByConstruction entry, matches no slice: "+key)
		}
	}
	sort.Strings(found)
	if len(found) > 0 {
		t.Errorf("%d string slice(s) cut at a byte budget and can split a UTF-8 character. "+
			"Use textutil.TruncateBytes, or, if the value is ASCII by construction, add it to "+
			"asciiByConstruction with the reason:\n  %s", len(found), strings.Join(found, "\n  "))
	}
}

// validUTF8Args returns the slice expressions passed directly to strings.ToValidUTF8.
func validUTF8Args(info *types.Info, body *ast.BlockStmt) map[*ast.SliceExpr]bool {
	out := map[*ast.SliceExpr]bool{}
	ast.Inspect(body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) == 0 || !isFunc(info, call, "strings", "ToValidUTF8") {
			return true
		}
		if se, ok := ast.Unparen(call.Args[0]).(*ast.SliceExpr); ok {
			out[se] = true
		}
		return true
	})
	return out
}

func isFunc(info *types.Info, call *ast.CallExpr, pkg, name string) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	fn, ok := info.Uses[sel.Sel].(*types.Func)
	return ok && fn.Pkg() != nil && fn.Pkg().Path() == pkg && fn.Name() == name
}

// walksBackToRuneStart reports `for obj > 0 && !utf8.RuneStart(s[obj]) { obj-- }` in body: after
// that loop obj is on a rune boundary whatever it started as.
func walksBackToRuneStart(info *types.Info, body *ast.BlockStmt, obj types.Object) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		loop, ok := n.(*ast.ForStmt)
		if !ok || loop.Cond == nil || found {
			return !found
		}
		checksRuneStart := false
		ast.Inspect(loop.Cond, func(c ast.Node) bool {
			call, ok := c.(*ast.CallExpr)
			if ok && isFunc(info, call, "unicode/utf8", "RuneStart") && len(call.Args) == 1 {
				if ix, ok := call.Args[0].(*ast.IndexExpr); ok {
					if id, ok := ix.Index.(*ast.Ident); ok && info.ObjectOf(id) == obj {
						checksRuneStart = true
					}
				}
			}
			return true
		})
		if !checksRuneStart {
			return true
		}
		for _, st := range loop.Body.List {
			if dec, ok := st.(*ast.IncDecStmt); ok && dec.Tok == token.DEC {
				if id, ok := dec.X.(*ast.Ident); ok && info.ObjectOf(id) == obj {
					found = true
				}
			}
		}
		return true
	})
	return found
}

func isString(info *types.Info, e ast.Expr) bool {
	t := info.TypeOf(e)
	if t == nil {
		return false
	}
	b, ok := t.Underlying().(*types.Basic)
	return ok && b.Info()&types.IsString != 0
}

func isZeroOrNil(info *types.Info, e ast.Expr) bool {
	if e == nil {
		return true
	}
	tv := info.Types[e]
	return tv.Value != nil && tv.Value.String() == "0"
}

// located reports whether every value the bound can hold is a rune boundary.
func located(info *types.Info, body *ast.BlockStmt, e ast.Expr) bool {
	return locatedExpr(info, body, e, map[types.Object]bool{})
}

func locatedExpr(info *types.Info, body *ast.BlockStmt, e ast.Expr, seen map[types.Object]bool) bool {
	switch x := ast.Unparen(e).(type) {
	case *ast.BinaryExpr:
		// idx + len("</html>"), colon + 1, len(s) - 1: a located position plus or minus a constant.
		// KNOWN LIMIT: this is a boundary only when the constant steps over whole runes, as it does
		// past a found ASCII delimiter (the only shape in the tree today). The gate does not prove
		// that; it accepts the shape. Both sides must be located or constant.
		if x.Op != token.ADD && x.Op != token.SUB {
			return false
		}
		// len(s) - 1 steps back one BYTE, not one character: never located. Subtracting the
		// length of a string (len(base) - len(".gguf")) is.
		if tv := info.Types[x.Y]; x.Op == token.SUB && tv.Value != nil && !isLenCall(info, x.Y) {
			return false
		}
		return locatedOrConst(info, body, x.X, seen) && locatedOrConst(info, body, x.Y, seen)
	case *ast.CallExpr:
		return locatingCall(info, x)
	case *ast.IndexExpr:
		// loc[0] from regexp FindStringIndex.
		return locatedExpr(info, body, x.X, seen)
	case *ast.Ident:
		obj := info.ObjectOf(x)
		if obj == nil {
			return false
		}
		if seen[obj] {
			return true // a cycle through located assignments
		}
		seen[obj] = true
		return walksBackToRuneStart(info, body, obj) || varAlwaysLocated(info, body, obj, seen)
	}
	return false
}

func locatedOrConst(info *types.Info, body *ast.BlockStmt, e ast.Expr, seen map[types.Object]bool) bool {
	if tv := info.Types[e]; tv.Value != nil {
		return true
	}
	if call, ok := ast.Unparen(e).(*ast.CallExpr); ok && isBuiltin(info, call, "len") {
		return true
	}
	return locatedExpr(info, body, e, seen)
}

// locatingCall reports a call whose result is a byte position found by a search, or len().
func locatingCall(info *types.Info, call *ast.CallExpr) bool {
	if isBuiltin(info, call, "len") {
		return true
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	fn, ok := info.Uses[sel.Sel].(*types.Func)
	if !ok || fn.Pkg() == nil {
		return false
	}
	name := fn.Name()
	switch fn.Pkg().Path() {
	case "strings", "bytes":
		return strings.HasPrefix(name, "Index") || strings.HasPrefix(name, "LastIndex")
	case "regexp":
		return strings.HasPrefix(name, "Find") && strings.HasSuffix(name, "Index")
	}
	return false
}

func isLenCall(info *types.Info, e ast.Expr) bool {
	call, ok := ast.Unparen(e).(*ast.CallExpr)
	return ok && isBuiltin(info, call, "len")
}

func decodesRune(info *types.Info, e ast.Expr) bool {
	call, ok := ast.Unparen(e).(*ast.CallExpr)
	return ok && (isFunc(info, call, "unicode/utf8", "DecodeRuneInString") ||
		isFunc(info, call, "unicode/utf8", "DecodeLastRuneInString"))
}

// asciiEncoding reports a hex or base64 encoding: every byte of its result is ASCII, so no cut of
// it can split a rune.
func asciiEncoding(info *types.Info, e ast.Expr) bool {
	call, ok := ast.Unparen(e).(*ast.CallExpr)
	if !ok {
		return false
	}
	if isFunc(info, call, "encoding/hex", "EncodeToString") {
		return true
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	fn, ok := info.Uses[sel.Sel].(*types.Func)
	return ok && fn.Pkg() != nil && fn.Pkg().Path() == "encoding/base64" && fn.Name() == "EncodeToString"
}

func isBuiltin(info *types.Info, call *ast.CallExpr, name string) bool {
	id, ok := ast.Unparen(call.Fun).(*ast.Ident)
	if !ok {
		return false
	}
	b, ok := info.Uses[id].(*types.Builtin)
	return ok && b.Name() == name
}

// varAlwaysLocated reports whether every assignment to obj inside body gives it a located value.
// A variable with no assignment found here (a parameter, a field) is not located.
func varAlwaysLocated(info *types.Info, body *ast.BlockStmt, obj types.Object, seen map[types.Object]bool) bool {
	assigned, ok := false, true
	check := func(rhs ast.Expr) {
		assigned = true
		if rhs == nil || !locatedOrConst(info, body, rhs, seen) {
			ok = false
		}
	}
	ast.Inspect(body, func(n ast.Node) bool {
		switch s := n.(type) {
		case *ast.AssignStmt:
			for i, l := range s.Lhs {
				id, isID := l.(*ast.Ident)
				if !isID || info.ObjectOf(id) != obj {
					continue
				}
				switch {
				case s.Tok != token.ASSIGN && s.Tok != token.DEFINE:
					// i += k, i -= k: located only if i was and k is constant.
					check(s.Rhs[0])
				case len(s.Rhs) == len(s.Lhs):
					check(s.Rhs[i])
				case len(s.Rhs) == 1 && i == 0:
					check(s.Rhs[0])
				case len(s.Rhs) == 1 && i == 1 && decodesRune(info, s.Rhs[0]):
					// _, size := utf8.DecodeRuneInString(s): the width of one whole rune.
					assigned = true
				default:
					check(nil)
				}
			}
		case *ast.ValueSpec:
			for i, id := range s.Names {
				if info.ObjectOf(id) != obj {
					continue
				}
				if i < len(s.Values) {
					check(s.Values[i])
				} else {
					check(nil)
				}
			}
		case *ast.RangeStmt:
			if id, isID := s.Key.(*ast.Ident); isID && info.ObjectOf(id) == obj {
				assigned = true
				if !isString(info, s.X) {
					ok = false // a range index over a slice counts elements, not bytes
				}
			}
			if id, isID := s.Value.(*ast.Ident); isID && info.ObjectOf(id) == obj {
				// for _, loc := range re.FindAllStringIndex(...): each loc holds located positions.
				check(s.X)
			}
		case *ast.IncDecStmt:
			if id, isID := s.X.(*ast.Ident); isID && info.ObjectOf(id) == obj {
				check(nil) // i++ / i-- steps by one byte, not one rune
			}
		}
		return true
	})
	return assigned && ok
}
