package llm

// Code organization: test file split by responsibility (~500-line cap).

import "testing"

// A model that FACTORS its solution must not score zero for it.
//
// THE DEFECT THIS PINS, measured on a real answer. The harness compiled only the contracted
// function, extracted on its own. Qwen2.5-Coder-7B answered the to_upper assignment with an
// idiomatic strings.Map plus a rune helper, and extracting Upper alone dropped toUpper: the build
// failed on "undefined: toUpper" and a correct answer scored 0.00 "correctness ungradable".
//
// The benchmark was rewarding models that inline everything into one function and punishing ones
// that factor, which is the opposite of what it claims to measure, and completely invisible in the
// score. Replayed through the fix, the same answer scores 1.00 at 100% over 200 randomized inputs.
//
// The `main` and import handling is load-bearing, not incidental: buildDriverProgram supplies its
// own package clause and import block, so passing a whole file produced two package clauses and
// did not parse, and the model's demo main collides with the driver's.
func TestRunCodingBenchmark_GradesAFactoredSolution(t *testing.T) {
	asn, ok := LookupCodingAssignment("to_upper")
	if !ok {
		t.Skip("to_upper assignment not registered")
	}

	// The shape that failed: package clause, imports, a helper, and a demo main whose fmt is
	// not even imported. Every one of those is something a real model emits.
	answer := "Here is the function:\n\n```go\npackage main\n\nimport (\n\t\"strings\"\n\t\"unicode\"\n)\n\n" +
		"func Upper(s string) string {\n\treturn strings.Map(toUpper, s)\n}\n\n" +
		"func toUpper(r rune) rune {\n\tif unicode.IsLetter(r) {\n\t\treturn unicode.ToUpper(r)\n\t}\n\treturn r\n}\n\n" +
		"func main() {\n\tfmt.Println(Upper(\"hello\"))\n}\n```\n"

	res := RunCodingBenchmark(asn, answer, 12345)

	if !res.Evidence.Compiled {
		t.Fatalf("a factored solution did not compile: %s", res.Evidence.QualitativeSummary)
	}
	if res.Evidence.CorrectnessFraction < 1 {
		t.Fatalf("correctness %.0f%% on a correct answer: %s",
			res.Evidence.CorrectnessFraction*100, res.Evidence.QualitativeSummary)
	}
	if res.Score < 0.9 {
		t.Fatalf("score %.2f for a correct, idiomatic, compiling answer: %s",
			res.Score, res.Evidence.QualitativeSummary)
	}
}

// A genuinely broken artifact must still fail. The fix removes the model's main and import block
// so the driver can supply its own; it must not become a rewriter that repairs bad code, or the
// compile gate stops meaning anything.
func TestRunCodingBenchmark_StillFailsCodeThatDoesNotCompile(t *testing.T) {
	asn, ok := LookupCodingAssignment("to_upper")
	if !ok {
		t.Skip("to_upper assignment not registered")
	}
	broken := "```go\nfunc Upper(s string) string {\n\treturn strings.Map(missingHelper, s)\n}\n```\n"
	res := RunCodingBenchmark(asn, broken, 12345)
	if res.Evidence.Compiled {
		t.Fatal("an artifact calling an undefined helper must not compile; the gate has to keep biting")
	}
}
