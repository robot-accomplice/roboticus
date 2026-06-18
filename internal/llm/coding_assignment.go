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
// All starter assignments use a `func(string) string` contract so the
// existing sandboxed extraction/execution infra (extractGoStringToStringFunction,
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

// codingAssignments is the starter set: small but real (string / number /
// slice ops expressed over the string contract), enough to be a signal, not
// 50. Each oracle is deliberately written DIFFERENTLY from any obvious model
// answer so equality is the test, not source identity.
var codingAssignments = []CodingAssignment{
	{
		ID:        "reverse_string",
		Prompt:    "Write a Go function `func Reverse(s string) string` that returns s with its characters (runes) reversed.",
		FuncName:  "Reverse",
		Signature: "func Reverse(string) string",
		Oracle:    oracleReverse,
		GenInput:  genUnicodeString,
	},
	{
		ID:        "to_upper",
		Prompt:    "Write a Go function `func Upper(s string) string` that returns s with every ASCII letter uppercased (non-letters unchanged).",
		FuncName:  "Upper",
		Signature: "func Upper(string) string",
		Oracle:    oracleUpperASCII,
		GenInput:  genASCIIMixedString,
	},
	{
		ID:        "count_vowels",
		Prompt:    "Write a Go function `func CountVowels(s string) string` that returns the decimal count of ASCII vowels (a,e,i,o,u, case-insensitive) in s, as a string.",
		FuncName:  "CountVowels",
		Signature: "func CountVowels(string) string",
		Oracle:    oracleCountVowels,
		GenInput:  genASCIIMixedString,
	},
	{
		ID:        "digit_sum",
		Prompt:    "Write a Go function `func DigitSum(s string) string` that sums the decimal digits appearing in s and returns the sum as a string (no digits => \"0\").",
		FuncName:  "DigitSum",
		Signature: "func DigitSum(string) string",
		Oracle:    oracleDigitSum,
		GenInput:  genDigitHeavyString,
	},
	{
		ID:        "dedup_runes",
		Prompt:    "Write a Go function `func Dedup(s string) string` that removes consecutive duplicate runes, keeping the first of each run (\"aabbc\" => \"abc\").",
		FuncName:  "Dedup",
		Signature: "func Dedup(string) string",
		Oracle:    oracleDedupConsecutive,
		GenInput:  genRepeatyString,
	},
	{
		ID:        "sort_chars",
		Prompt:    "Write a Go function `func SortChars(s string) string` that returns the bytes of s sorted ascending (operate on bytes, not runes).",
		FuncName:  "SortChars",
		Signature: "func SortChars(string) string",
		Oracle:    oracleSortBytes,
		GenInput:  genASCIIMixedString,
	},
}

// CodingAssignments returns the starter assignment set. Returned by value so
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

func oracleCountVowels(s string) string {
	count := 0
	for _, c := range s {
		switch c {
		case 'a', 'e', 'i', 'o', 'u', 'A', 'E', 'I', 'O', 'U':
			count++
		}
	}
	return itoa(count)
}

func oracleDigitSum(s string) string {
	sum := 0
	for _, c := range s {
		if c >= '0' && c <= '9' {
			sum += int(c - '0')
		}
	}
	return itoa(sum)
}

func oracleDedupConsecutive(s string) string {
	out := make([]rune, 0, len(s))
	var prev rune
	have := false
	for _, c := range s {
		if have && c == prev {
			continue
		}
		out = append(out, c)
		prev = c
		have = true
	}
	return string(out)
}

func oracleSortBytes(s string) string {
	b := []byte(s)
	// Insertion sort — deliberately not the obvious sort.Slice call.
	for i := 1; i < len(b); i++ {
		for j := i; j > 0 && b[j-1] > b[j]; j-- {
			b[j-1], b[j] = b[j], b[j-1]
		}
	}
	return string(b)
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

func genDigitHeavyString(r *rand.Rand) string {
	n := r.Intn(16)
	if r.Intn(10) == 0 {
		return ""
	}
	const pool = "0123456789 abc"
	out := make([]byte, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, pool[r.Intn(len(pool))])
	}
	return string(out)
}

func genRepeatyString(r *rand.Rand) string {
	// Produces runs of repeated runes so consecutive-dedup edges are exercised.
	if r.Intn(10) == 0 {
		return ""
	}
	pool := []rune{'a', 'b', 'c', '世', '🙂'}
	out := make([]rune, 0, 16)
	for i := 0; i < r.Intn(6)+1; i++ {
		c := pool[r.Intn(len(pool))]
		for j := 0; j < r.Intn(3)+1; j++ {
			out = append(out, c)
		}
	}
	return string(out)
}
