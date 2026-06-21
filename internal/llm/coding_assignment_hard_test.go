package llm

import (
	"math/rand"
	"strings"
	"testing"
)

// These lock the THREE harder assignments added to graduate the coding corpus
// out of intro string functions. The oracles are the benchmark's ground truth,
// so a wrong oracle silently corrupts every score — they are pinned on fixed
// cases here. The generators must produce inputs the oracle can evaluate (the
// expr generator in particular must never emit a division by zero, which would
// panic the integer oracle), and the bracket generator must produce BOTH
// outcomes so the task discriminates.

func TestOracleBalanced(t *testing.T) {
	cases := map[string]string{
		"":         "true",
		"()":       "true",
		"([{}])":   "true",
		"a(b)[c]":  "true",
		"(]":       "false",
		"(":        "false",
		")":        "false",
		"([)]":     "false",
		"{[()]}xx": "true",
		")(":       "false",
	}
	for in, want := range cases {
		if got := oracleBalanced(in); got != want {
			t.Errorf("oracleBalanced(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestOracleRLDecode(t *testing.T) {
	cases := map[string]string{
		"":        "",
		"a1":      "a",
		"a3":      "aaa",
		"a3b12c1": "aaabbbbbbbbbbbbc",
		"z10":     "zzzzzzzzzz",
	}
	for in, want := range cases {
		if got := oracleRLDecode(in); got != want {
			t.Errorf("oracleRLDecode(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestOracleEval(t *testing.T) {
	cases := map[string]string{
		"100":       "100",
		"2+3*4":     "14", // precedence
		"(2+3)*4":   "20", // parens override precedence
		"10-2-3":    "5",  // left-associative subtraction
		"8/3":       "2",  // integer division toward zero
		"2-5":       "-3", // negative result
		"2*(3+4)-1": "13", // nested
		"((1+2)*3)": "9",  // redundant nesting
		"7-2*3":     "1",  // precedence with subtraction
		"20/3/2":    "3",  // left-assoc division (20/3=6, 6/2=3)
	}
	for in, want := range cases {
		if got := oracleEval(in); got != want {
			t.Errorf("oracleEval(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestGenArithExpr_NeverDividesByZero(t *testing.T) {
	// The oracle uses Go integer division, which PANICS on /0. Driving it over
	// many generated expressions proves the generator's no-zero-divisor invariant
	// (a recover here would turn a generator regression into a clear failure).
	defer func() {
		if rec := recover(); rec != nil {
			t.Fatalf("oracleEval panicked on a generated expression (div-by-zero?): %v", rec)
		}
	}()
	r := rand.New(rand.NewSource(int64(20260620)))
	for i := 0; i < 2000; i++ {
		expr := genArithExpr(r)
		if strings.TrimSpace(expr) == "" {
			t.Fatalf("genArithExpr produced empty expression")
		}
		if strings.ContainsAny(expr, " \t\n") {
			t.Fatalf("genArithExpr produced spaces: %q", expr)
		}
		_ = oracleEval(expr) // must not panic
	}
}

func TestGenBracketString_ProducesBothOutcomes(t *testing.T) {
	r := rand.New(rand.NewSource(int64(20260620)))
	var sawTrue, sawFalse bool
	for i := 0; i < 1000 && (!sawTrue || !sawFalse); i++ {
		switch oracleBalanced(genBracketString(r)) {
		case "true":
			sawTrue = true
		case "false":
			sawFalse = true
		}
	}
	if !sawTrue || !sawFalse {
		t.Fatalf("genBracketString must yield both balanced and unbalanced cases (true=%v false=%v)", sawTrue, sawFalse)
	}
}

func TestGenRLEncoded_IsWellFormed(t *testing.T) {
	r := rand.New(rand.NewSource(int64(20260620)))
	for i := 0; i < 1000; i++ {
		in := genRLEncoded(r)
		// Every run is a lowercase letter followed by >= 1 digit; decoding then
		// re-counting must be self-consistent (no panic, deterministic).
		out := oracleRLDecode(in)
		if in == "" && out != "" {
			t.Fatalf("empty input decoded to %q", out)
		}
		if len(out) < len(strings.Map(func(rn rune) rune {
			if rn >= 'a' && rn <= 'z' {
				return rn
			}
			return -1
		}, in)) {
			t.Fatalf("RLDecode(%q)=%q dropped letters", in, out)
		}
	}
}
