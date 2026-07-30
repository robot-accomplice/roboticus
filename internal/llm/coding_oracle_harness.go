// Code organization: part of package llm, split from coding_assignment.go
// (~500-line cap). The 3-axis execution-grounded harness.
//
// EVERY axis is decided by RUNNING THE TOOLCHAIN or by comparing the model's
// actual output to the in-process reference oracle — there is NO LLM-judge and
// NO model self-report anywhere below:
//
//	axis 1 COMPILE  — `go build` the model's function in the sandbox.
//	axis 2 CORRECT  — run the model's function over N randomized inputs IN THE
//	                  SANDBOX, then compare each output to Oracle(in) in-process.
//	axis 3 FMT/LINT — `gofmt -l` (formatted?) + `go vet` (static analysis).
//
// Model code is executed ONLY through the existing sandboxed subprocess env
// (codeArtifactCommandEnv: no network, scrubbed env, temp dir, bounded
// timeout, shared GOCACHE). Model code is NEVER run in-process.
package llm

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"math/rand"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/tools/imports"
)

// CodingBenchmarkResult is the full outcome of one assignment evaluation.
type CodingBenchmarkResult struct {
	// ToolchainMissing propagates the environment fact to the caller so an exercise row can be
	// classed as INFRA rather than as a model quality failure. Without it the 0.00 is
	// indistinguishable from a real compile failure and lands in the scorecard the router reads.
	ToolchainMissing bool
	Score            float64
	Evidence         CodingArtifactEvidence
}

// RunCodingBenchmark scores a model artifact against an assignment on the
// three machine-checkable axes. seed makes the randomized correctness oracle
// reproducible; it is recorded in the evidence.
func RunCodingBenchmark(asn CodingAssignment, content string, seed int64) CodingBenchmarkResult {
	evidence := CodingArtifactEvidence{
		Evaluator:   "execution_grounded:" + asn.ID,
		Seed:        seed,
		Contract:    asn.Signature,
		Language:    "go",
		SyntaxCheck: ArtifactEvidenceSkipped,
		VetCheck:    ArtifactEvidenceSkipped,
	}

	// The toolchain is checked BEFORE the artifact, because its absence is a fact about this machine
	// and says nothing about the response. Deciding it later would already have produced a verdict
	// ("does not compile") that the environment, not the model, earned.
	if !codeArtifactToolAvailable("go") {
		evidence.ToolchainMissing = true
		evidence.QualitativeSummary = "Go toolchain unavailable on the grading host: coding axes ungradable (this is NOT a statement about the response)"
		return CodingBenchmarkResult{Score: 0.0, Evidence: evidence, ToolchainMissing: true}
	}

	artifact := extractPrimaryCodeArtifact(content)
	if artifact.Code == "" {
		evidence.QualitativeSummary = "no code artifact found in the response"
		return CodingBenchmarkResult{Score: 0.0, Evidence: evidence}
	}
	evidence.ArtifactFound = true
	evidence.Fenced = artifact.Fenced

	src := normalizeGoArtifactSource(artifact.Code)
	// Existence and signature only: the contract check stays, but what gets COMPILED is the
	// whole artifact (below), because the contracted function is routinely not the whole answer.
	_, ok := extractNamedGoStringFunction(src, asn.FuncName)
	if !ok {
		evidence.QualitativeSummary = fmt.Sprintf("no top-level %q matching the %s contract", asn.FuncName, asn.Signature)
		evidence.SyntaxCheck = ArtifactEvidenceFailed
		return CodingBenchmarkResult{Score: 0.05, Evidence: evidence}
	}

	// Generate the randomized inputs ONCE from the seed, so the same sequence
	// drives the sandbox run and the in-process oracle.
	inputs := generateCodingInputs(asn, seed)

	// axis 1 + axis 2: compile + drive in the sandbox.
	// The whole artifact minus its own main, not the contracted function alone: a model that
	// factors its solution across declarations must not lose the rest of its own program.
	runOut := runArtifactOverInputs(asn.FuncName, artifactSourceForHarness(src), inputs)
	evidence.Compiled = runOut.compiled
	if runOut.compiled {
		evidence.SyntaxCheck = ArtifactEvidencePassed
	} else {
		evidence.SyntaxCheck = ArtifactEvidenceFailed
	}

	if runOut.compiled {
		matched, total, firstIn, firstGot, firstWant := compareToOracle(asn, inputs, runOut.outputs)
		evidence.CorrectnessTotal = total
		if total > 0 {
			evidence.CorrectnessFraction = float64(matched) / float64(total)
		}
		if matched < total {
			evidence.FirstFailingInput = firstIn
			evidence.FirstFailingOutput = firstGot
			evidence.FirstFailingExpected = firstWant
		}
		// axis 3: gofmt + vet (only meaningful on compiling code).
		evidence.GofmtClean = gofmtClean(src)
		if runGoVetOnArtifact(resolveGoImports(src)) {
			evidence.VetCheck = ArtifactEvidencePassed
		} else {
			evidence.VetCheck = ArtifactEvidenceFailed
		}
	} else {
		// COMPILE IS A GATE: non-compiling => correctness is 0.
		evidence.CorrectnessTotal = len(inputs)
		evidence.CorrectnessFraction = 0
		evidence.GofmtClean = false
		evidence.VetCheck = ArtifactEvidenceSkipped
	}

	score := composeCodingScore(evidence)
	evidence.QualitativeSummary = summarizeCodingAxes(asn, evidence)
	return CodingBenchmarkResult{Score: score, Evidence: evidence}
}

// generateCodingInputs builds the reproducible input sequence for a seed.
func generateCodingInputs(asn CodingAssignment, seed int64) []string {
	r := rand.New(rand.NewSource(seed))
	inputs := make([]string, 0, codingBenchmarkN)
	for i := 0; i < codingBenchmarkN; i++ {
		inputs = append(inputs, asn.GenInput(r))
	}
	return inputs
}

// compareToOracle compares sandbox outputs to the in-process oracle. Returns
// (matched, total, firstFailingInput, firstFailingOutput, firstFailingExpected).
func compareToOracle(asn CodingAssignment, inputs, outputs []string) (int, int, string, string, string) {
	total := len(inputs)
	matched := 0
	var firstIn, firstGot, firstWant string
	failed := false
	for i, in := range inputs {
		want := asn.Oracle(in)
		var got string
		if i < len(outputs) {
			got = outputs[i]
		}
		// A short output slice (sandbox produced fewer lines than inputs) is a
		// correctness failure, not a crash we hide.
		if i < len(outputs) && got == want {
			matched++
			continue
		}
		if !failed {
			firstIn, firstGot, firstWant = in, got, want
			failed = true
		}
	}
	return matched, total, firstIn, firstGot, firstWant
}

type artifactRunOutput struct {
	compiled bool
	outputs  []string
}

// runArtifactOverInputs writes a sandbox Go program (the model's function plus
// a driver main) that reads base64 inputs and prints base64 outputs, then runs
// it under the sandboxed command env. The driver isolates the model's function
// behind base64 so arbitrary bytes (newlines, unicode) round-trip safely.
func runArtifactOverInputs(fnName, fnSource string, inputs []string) artifactRunOutput {
	dir, err := os.MkdirTemp("", "roboticus-coding-bench-*")
	if err != nil {
		return artifactRunOutput{}
	}
	defer func() { _ = os.RemoveAll(dir) }()

	var inBuf bytes.Buffer
	for _, in := range inputs {
		inBuf.WriteString(base64.StdEncoding.EncodeToString([]byte(in)))
		inBuf.WriteByte('\n')
	}
	inputPath := filepath.Join(dir, "inputs.txt")
	if err := os.WriteFile(inputPath, inBuf.Bytes(), 0o600); err != nil {
		return artifactRunOutput{}
	}

	program := resolveGoImports(buildDriverProgram(fnName, fnSource))
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(program), 0o600); err != nil {
		return artifactRunOutput{}
	}

	ctx, cancel := context.WithTimeout(context.Background(), codeArtifactEvalTimeout)
	defer cancel()
	cmd := newCodeArtifactCommand(ctx, dir, "go", "run", ".", "inputs.txt")
	cmd.Env = append(cmd.Env, "GO111MODULE=off")
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		// `go run` fails on a compile error OR a runtime panic. Distinguish:
		// if we got ANY stdout the program ran (compiled); otherwise treat as
		// a compile failure. A separate build check makes this deterministic.
		if !artifactCompiles(dir) {
			return artifactRunOutput{compiled: false}
		}
		// Compiled but crashed mid-run: salvage whatever it printed.
		return artifactRunOutput{compiled: true, outputs: decodeOutputs(stdout.String())}
	}
	return artifactRunOutput{compiled: true, outputs: decodeOutputs(stdout.String())}
}

// artifactCompiles runs `go build` in the prepared dir as the AUTHORITATIVE
// compile axis decision (independent of the run's exit code).
func artifactCompiles(dir string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), codeArtifactEvalTimeout)
	defer cancel()
	cmd := newCodeArtifactCommand(ctx, dir, "go", "build", "-o", filepath.Join(dir, "artifact.bin"), ".")
	cmd.Env = append(cmd.Env, "GO111MODULE=off")
	return cmd.Run() == nil
}

// outputLineMarker prefixes every driver output line so that an EMPTY output
// (base64 of "") is still a non-empty line. Without it, a trailing empty-string
// output is collapsed by newline-trimming and the output count drifts below the
// input count, miscounting a correct artifact as wrong (an off-by-one against
// the empty-string input). Decided by the round-trip, not a heuristic.
const outputLineMarker = ">"

func decodeOutputs(stdout string) []string {
	// Keep interior AND trailing empties: split on "\n" and drop only the final
	// element produced by the terminating newline.
	lines := strings.Split(stdout, "\n")
	if n := len(lines); n > 0 && lines[n-1] == "" {
		lines = lines[:n-1]
	}
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if !strings.HasPrefix(line, outputLineMarker) {
			// A line without the marker means the program crashed mid-line or
			// printed unexpected output: a wrong-output signal, not a panic.
			out = append(out, "\x00protocol-error\x00")
			continue
		}
		payload := strings.TrimSpace(line[len(outputLineMarker):])
		if payload == "" {
			out = append(out, "")
			continue
		}
		decoded, err := base64.StdEncoding.DecodeString(payload)
		if err != nil {
			out = append(out, "\x00decode-error\x00")
			continue
		}
		out = append(out, string(decoded))
	}
	return out
}

// buildDriverProgram emits the sandbox program. The model's function source is
// inlined verbatim; main() reads base64 inputs and prints base64 outputs.
func buildDriverProgram(fnName, fnSource string) string {
	return fmt.Sprintf(`package main

import (
	"bufio"
	"encoding/base64"
	"fmt"
	"os"
)

%s

func main() {
	f, err := os.Open(os.Args[1])
	if err != nil {
		os.Exit(1)
	}
	defer f.Close()
	w := bufio.NewWriter(os.Stdout)
	defer w.Flush()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		raw, derr := base64.StdEncoding.DecodeString(sc.Text())
		if derr != nil {
			fmt.Fprintln(w, "")
			continue
		}
		out := %s(string(raw))
		fmt.Fprintln(w, %q+base64.StdEncoding.EncodeToString([]byte(out)))
	}
}
`, fnSource, fnName, outputLineMarker)
}

// resolveGoImports adds the standard-library imports a snippet references but
// omits (and drops unused ones) via goimports. Chat-style inline code routinely
// leaves out the import block — a model that writes `strings.Builder` inline
// without `import "strings"` is producing a CORRECT algorithm, and the fixed
// import list the driver wraps it in would otherwise fail the compile gate and
// score the answer 0. Pure std-lib resolution is deterministic and needs no
// network. On any error the original source is returned unchanged, so a
// genuinely non-compiling artifact still fails the compile gate loudly.
func resolveGoImports(src string) string {
	out, err := imports.Process("artifact.go", []byte(src), nil)
	if err != nil {
		return src
	}
	return string(out)
}

// normalizeGoArtifactSource ensures a package clause for parsing/build and a
// single trailing newline. The trailing newline matters for the format axis:
// gofmt treats a file with no final newline as unformatted, and the fenced
// extraction TrimSpaces it off — so without re-adding it, a perfectly
// formatted artifact would be wrongly flagged for the extractor's whitespace
// handling rather than the model's own formatting.
func normalizeGoArtifactSource(code string) string {
	src := strings.TrimSpace(code)
	if !strings.Contains(src, "package ") {
		src = "package main\n\n" + src
	}
	return src + "\n"
}

// extractNamedGoStringFunction returns the source of a top-level
// `func <name>(string) string` declaration, or ok=false. Name-aware variant of
// extractGoStringToStringFunction so multiple assignments can coexist.
func extractNamedGoStringFunction(src, name string) (string, bool) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "artifact.go", src, parser.AllErrors)
	if err != nil {
		return "", false
	}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Name == nil || fn.Name.Name != name {
			continue
		}
		if !goFuncIsStringToString(fn) {
			continue
		}
		var buf bytes.Buffer
		if err := printer.Fprint(&buf, fset, fn); err != nil {
			return "", false
		}
		return buf.String(), true
	}
	return "", false
}

// gofmtClean reports whether `gofmt -l` lists the artifact (a listed file is
// NOT gofmt-clean). Decided by the gofmt tool, not a heuristic.
func gofmtClean(src string) bool {
	dir, err := os.MkdirTemp("", "roboticus-gofmt-*")
	if err != nil {
		return false
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "artifact.go")
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), codeArtifactEvalTimeout)
	defer cancel()
	cmd := newCodeArtifactCommand(ctx, dir, "gofmt", "-l", path)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return false
	}
	// gofmt -l prints the path of any file that is NOT formatted; empty output
	// means clean.
	return strings.TrimSpace(stdout.String()) == ""
}

// artifactSourceForHarness returns the model's artifact with its own `func main` removed, keeping
// every other top-level declaration.
//
// THE DEFECT THIS CLOSES: the harness compiled ONLY the contracted function, extracted on its own.
// A model that factored its solution across declarations, which is ordinary Go, lost the rest of
// its own program. Measured: Qwen2.5-Coder-7B answered the to_upper assignment with
//
//	func Upper(s string) string { return strings.Map(toUpper, s) }
//	func toUpper(r rune) rune   { ... }
//
// which is idiomatic and correct. Extracting Upper alone dropped toUpper, the build failed on
// `undefined: toUpper`, and a right answer scored 0.00 "correctness ungradable". The benchmark was
// rewarding models that inline everything into one function and punishing ones that factor, which
// is the opposite of what it claims to measure and invisible in the score.
//
// Only `func main` is dropped, because the driver supplies its own and two would collide. Its
// removal also disposes of the demo code models like to print usage examples, which is where an
// unimported fmt tends to appear; goimports then resolves what the surviving declarations actually
// need. A parse failure returns the input unchanged so a syntactically broken artifact still fails
// the compile gate on its own merits rather than being silently rewritten.
func artifactSourceForHarness(src string) string {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "artifact.go", src, parser.ParseComments)
	if err != nil {
		return src
	}
	// Declarations only: no package clause and no import block. buildDriverProgram supplies
	// its own header and inlines this verbatim, so passing a whole file yields TWO package
	// clauses and a duplicate import set, which does not parse. goimports runs over the
	// assembled program afterwards and adds exactly what the surviving declarations need.
	var buf bytes.Buffer
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name != nil && fn.Name.Name == "main" {
			continue
		}
		if gd, ok := decl.(*ast.GenDecl); ok && gd.Tok == token.IMPORT {
			continue
		}
		if err := printer.Fprint(&buf, fset, decl); err != nil {
			return src
		}
		buf.WriteString("\n\n")
	}
	if strings.TrimSpace(buf.String()) == "" {
		return src
	}
	return buf.String()
}
