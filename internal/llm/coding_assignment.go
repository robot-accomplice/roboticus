// Code organization: part of package llm. The execution-grounded coding
// benchmark is split across coding_assignment.go (assignments + oracles +
// input generators), coding_oracle_harness.go (the 3-axis toolchain harness),
// and coding_score.go (scoring + evidence). Kept under the ~500-line cap.
//
// DESIGN — run-the-toolchain, never an LLM-judge, never self-report:
//
//	A CodingAssignment carries (1) a function-call CONTRACT (the exact
//	signature the model must produce, e.g. `func Reverse(string) string`),
//	(2) an in-process REFERENCE ORACLE — a known-correct Go implementation
//	of that same contract that runs in THIS process, and (3) a RANDOMIZED,
//	deterministic-seeded input GENERATOR. The benchmark scores the model's
//	artifact on three machine-checkable axes, each decided ONLY by running
//	the Go toolchain or by comparing the model's output to the oracle over
//	many generated inputs — there is no model-reported field and no
//	LLM-judge anywhere in the pipeline.
//
// All assignments use a `func(string) string` contract so the existing
// sandboxed extraction/execution infra (extractNamedGoStringFunction,
// newCodeArtifactCommand) is reused unchanged. Other languages and richer
// signatures slot in later behind the same CodingAssignment shape.
package llm

import (
	"math/rand"
)

// CodingAssignment is one execution-grounded coding task. The model is asked
// to produce a Go function matching FuncName with a `func(string) string`
// signature; the harness scores it against Oracle over GenInput-produced
// randomized inputs.
type CodingAssignment struct {
	// ID is the stable identifier used to wire matrix prompts to assignments
	// and to look an assignment up from CodingAssignments().
	ID string
	// Prompt is the natural-language task shown to the model.
	Prompt string
	// FuncName is the exact function name the model must define. The harness
	// extracts a top-level `func FuncName(string) string` from the artifact.
	FuncName string
	// Signature is the human-readable contract for reports/RCA.
	Signature string
	// Oracle is the KNOWN-CORRECT in-process reference implementation of the
	// contract. Correctness is `model(in) == Oracle(in)` over many inputs.
	// This runs in-process (trusted, our own code); only the MODEL'S code is
	// ever run in the sandbox.
	Oracle func(string) string
	// GenInput produces one randomized input from a seeded RNG. The same seed
	// reproduces the exact input sequence, so a failure is replayable.
	GenInput func(r *rand.Rand) string
}

// codingBenchmarkN is the number of RANDOMIZED inputs each artifact is driven
// over. A property/fuzz oracle (not a handful of fixed cases the model can
// overfit): 200 is enough to expose unicode/empty/boundary defects while
// staying inside codeArtifactEvalTimeout on a cold cache.
const codingBenchmarkN = 200

// codingAssignments is the active set, GRADED by difficulty so the benchmark
// discriminates strong from weak coders rather than only confirming intro
// competence. The five tiers ramp: ASCII transform (trivial) -> unicode-correct
// reversal (simple) -> stack-based bracket matcher (moderate) -> run-length
// decoder with multi-digit counts (complex) -> recursive-descent arithmetic
// evaluator with precedence, parentheses, and integer division (expert). Each
// oracle is written DIFFERENTLY from any obvious model answer so equality is the
// test, not source identity. The exercise matrix wires one tier per complexity.
var codingAssignments = []CodingAssignment{
	{
		ID:        "to_upper",
		Prompt:    "Write a Go function `func Upper(s string) string` that returns s with every ASCII letter uppercased (non-letters unchanged).",
		FuncName:  "Upper",
		Signature: "func Upper(string) string",
		Oracle:    oracleUpperASCII,
		GenInput:  genASCIIMixedString,
	},
	{
		ID:        "reverse_string",
		Prompt:    "Write a Go function `func Reverse(s string) string` that returns s with its characters (runes) reversed.",
		FuncName:  "Reverse",
		Signature: "func Reverse(string) string",
		Oracle:    oracleReverse,
		GenInput:  genUnicodeString,
	},
	{
		ID:        "balanced_brackets",
		Prompt:    "Write a Go function `func Balanced(s string) string` that returns \"true\" if every (), [], and {} in s is correctly matched and nested, otherwise \"false\". Ignore all other characters.",
		FuncName:  "Balanced",
		Signature: "func Balanced(string) string",
		Oracle:    oracleBalanced,
		GenInput:  genBracketString,
	},
	{
		ID:        "rle_decode",
		Prompt:    "Write a Go function `func RLDecode(s string) string` that decodes run-length encoding where each run is a single lowercase letter followed by a decimal count >= 1, e.g. \"a3b12c1\" => \"aaabbbbbbbbbbbbc\". Input is well-formed; empty input => empty output.",
		FuncName:  "RLDecode",
		Signature: "func RLDecode(string) string",
		Oracle:    oracleRLDecode,
		GenInput:  genRLEncoded,
	},
	{
		ID:        "expr_eval",
		Prompt:    "Write a Go function `func Eval(s string) string` that evaluates an integer arithmetic expression of non-negative integers with the binary operators + - * / and parentheses, honoring standard precedence and left-associativity, and returns the result as a decimal string. Division is integer division truncating toward zero; the input has no spaces, is well-formed, and never divides by zero.",
		FuncName:  "Eval",
		Signature: "func Eval(string) string",
		Oracle:    oracleEval,
		GenInput:  genArithExpr,
	},
}

// CodingAssignments returns the active assignment set. Returned by value so
// callers cannot mutate the package-level oracle definitions.
func CodingAssignments() []CodingAssignment {
	out := make([]CodingAssignment, len(codingAssignments))
	copy(out, codingAssignments)
	return out
}

// LookupCodingAssignment finds an assignment by ID.
func LookupCodingAssignment(id string) (CodingAssignment, bool) {
	for _, a := range codingAssignments {
		if a.ID == id {
			return a, true
		}
	}
	return CodingAssignment{}, false
}

// ── Reference oracles (in-process, known-correct) ──────────────────────────
// Each is written in a style unlikely to coincide with a model's answer, so
// the correctness axis tests OUTPUT EQUALITY, not source similarity.

func oracleReverse(s string) string {
	runes := []rune(s)
	for i, j := 0, len(runes)-1; i < j; i, j = i+1, j-1 {
		runes[i], runes[j] = runes[j], runes[i]
	}
	return string(runes)
}

func oracleUpperASCII(s string) string {
	b := []byte(s)
	for i := range b {
		if b[i] >= 'a' && b[i] <= 'z' {
			b[i] -= 'a' - 'A'
		}
	}
	return string(b)
}

// oracleBalanced decides bracket matching with an explicit stack; any close that
// does not match the most recent open (or a leftover open at end) is unbalanced.
func oracleBalanced(s string) string {
	pair := map[rune]rune{')': '(', ']': '[', '}': '{'}
	var stack []rune
	for _, c := range s {
		switch c {
		case '(', '[', '{':
			stack = append(stack, c)
		case ')', ']', '}':
			if len(stack) == 0 || stack[len(stack)-1] != pair[c] {
				return "false"
			}
			stack = stack[:len(stack)-1]
		}
	}
	if len(stack) == 0 {
		return "true"
	}
	return "false"
}

// oracleRLDecode expands "<letter><count>" runs. Counts are multi-digit; the
// input is assumed well-formed (every letter is followed by at least one digit).
func oracleRLDecode(s string) string {
	b := []byte(s)
	out := make([]byte, 0, len(b))
	i := 0
	for i < len(b) {
		ch := b[i]
		i++
		n := 0
		for i < len(b) && b[i] >= '0' && b[i] <= '9' {
			n = n*10 + int(b[i]-'0')
			i++
		}
		for k := 0; k < n; k++ {
			out = append(out, ch)
		}
	}
	return string(out)
}

// oracleEval evaluates the expression via a small recursive-descent parser:
// expr = term (('+'|'-') term)*, term = factor (('*'|'/') factor)*,
// factor = number | '(' expr ')'. Go's integer '/' truncates toward zero, which
// matches the contract; left-associativity falls out of the loops.
func oracleEval(s string) string {
	p := &exprParser{src: s}
	return itoa(p.parseExpr())
}

type exprParser struct {
	src string
	pos int
}

func (p *exprParser) peek() byte {
	if p.pos < len(p.src) {
		return p.src[p.pos]
	}
	return 0
}

func (p *exprParser) parseExpr() int {
	v := p.parseTerm()
	for {
		switch p.peek() {
		case '+':
			p.pos++
			v += p.parseTerm()
		case '-':
			p.pos++
			v -= p.parseTerm()
		default:
			return v
		}
	}
}

func (p *exprParser) parseTerm() int {
	v := p.parseFactor()
	for {
		switch p.peek() {
		case '*':
			p.pos++
			v *= p.parseFactor()
		case '/':
			p.pos++
			v /= p.parseFactor()
		default:
			return v
		}
	}
}

func (p *exprParser) parseFactor() int {
	if p.peek() == '(' {
		p.pos++
		v := p.parseExpr()
		if p.peek() == ')' {
			p.pos++
		}
		return v
	}
	n := 0
	for c := p.peek(); c >= '0' && c <= '9'; c = p.peek() {
		n = n*10 + int(c-'0')
		p.pos++
	}
	return n
}

// itoa avoids pulling strconv into the oracle set for one call site.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	if neg {
		return "-" + string(digits)
	}
	return string(digits)
}

// ── Randomized input generators (seeded => reproducible) ────────────────────

func genUnicodeString(r *rand.Rand) string {
	// Mixes ASCII, multi-byte runes, combining marks, and the empty string so
	// byte-level reversals/edits are exposed.
	n := r.Intn(12)
	if r.Intn(8) == 0 {
		return ""
	}
	pool := []rune{
		'a', 'b', 'Z', ' ', '1', '!',
		'é', 'ñ', 'Ω', '世', '🙂', '́', // includes a combining acute accent
	}
	out := make([]rune, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, pool[r.Intn(len(pool))])
	}
	return string(out)
}

func genASCIIMixedString(r *rand.Rand) string {
	n := r.Intn(14)
	if r.Intn(10) == 0 {
		return ""
	}
	const pool = "abcXYZ aeiou 0123 .,?"
	out := make([]byte, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, pool[r.Intn(len(pool))])
	}
	return string(out)
}

// genBracketString produces brackets interleaved with filler so both balanced
// and unbalanced cases occur (the empty and filler-only cases are balanced).
func genBracketString(r *rand.Rand) string {
	if r.Intn(8) == 0 {
		return ""
	}
	brackets := []byte{'(', ')', '[', ']', '{', '}'}
	const filler = "ab 12"
	n := r.Intn(14) + 1
	out := make([]byte, 0, n)
	for i := 0; i < n; i++ {
		if r.Intn(3) == 0 {
			out = append(out, filler[r.Intn(len(filler))])
		} else {
			out = append(out, brackets[r.Intn(len(brackets))])
		}
	}
	return string(out)
}

// genRLEncoded builds well-formed run-length input (letter + count 1..15), so
// multi-digit counts and the empty case are exercised.
func genRLEncoded(r *rand.Rand) string {
	if r.Intn(10) == 0 {
		return ""
	}
	runs := r.Intn(5) + 1
	out := make([]byte, 0, runs*3)
	for i := 0; i < runs; i++ {
		out = append(out, byte('a'+r.Intn(6)))
		out = append(out, []byte(itoa(r.Intn(15)+1))...)
	}
	return string(out)
}

// genArithExpr builds a well-formed, space-free arithmetic expression with
// bounded depth. Every '/' divisor is a nonzero literal (1..9), so the
// expression is guaranteed never to divide by zero.
func genArithExpr(r *rand.Rand) string {
	var build func(depth int) string
	build = func(depth int) string {
		if depth <= 0 || r.Intn(3) == 0 {
			return itoa(r.Intn(50))
		}
		op := []byte{'+', '-', '*', '/'}[r.Intn(4)]
		left := build(depth - 1)
		var right string
		if op == '/' {
			right = itoa(r.Intn(9) + 1) // 1..9, never zero
		} else {
			right = build(depth - 1)
		}
		expr := left + string(op) + right
		if r.Intn(2) == 0 {
			expr = "(" + expr + ")"
		}
		return expr
	}
	return build(r.Intn(3) + 1)
}
