package models

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strings"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/llm"
)

// benchmarkFaultPrompt is the attended implementation of llm.BenchmarkFaultAuthorizer: it stops
// the run, tells the operator what was detected, and asks whether to continue.
//
// It holds ONE bufio.Reader for both questions. cmdutil.Confirm builds a fresh reader per call,
// which is correct for a single prompt but can swallow buffered input between two consecutive
// ones -- and the second question here is the one that protects the stored baseline, so it must
// not be answered by a stray byte left over from the first.
type benchmarkFaultPrompt struct {
	in    io.Reader
	out   io.Writer
	lines *bufio.Reader
}

func newBenchmarkFaultPrompt(in io.Reader, out io.Writer) *benchmarkFaultPrompt {
	return &benchmarkFaultPrompt{in: in, out: out, lines: bufio.NewReader(in)}
}

// AuthorizeFaultedRun implements the two-stage decision the blocker specifies.
//
// Stage 1 asks whether to continue at all. Stage 2, reached only on yes, states the COST: a
// completed run replaces the stored scores for every model in it, so continuing through a run
// already known to be faulty destroys the last good baseline and bakes the fault into
// `models recommend` and the router priors. An operator told only "results may be inaccurate"
// would reasonably continue; one told "this erases what you have" may well not.
//
// Defaults are deliberately no on both. The safe action is to stop and fix the framework: the
// benchmark can always be re-run, whereas a baseline it overwrites is gone.
func (p *benchmarkFaultPrompt) AuthorizeFaultedRun(ctx context.Context, model, fault string, erasesModels []string) bool {
	// Everything goes to p.out, including the warnings. cmdutil.PrintWarn writes to global
	// stdout, so mixing it in here would split the prompt across two sinks -- indistinguishable
	// on a terminal, but it means the injected writer does not hold what the operator was
	// actually shown, and a test asserting on the transcript would be asserting on half of it.
	_, _ = fmt.Fprintf(p.out, "\n  %s benchmark paused: a FRAMEWORK fault was detected, not a model failure\n",
		cmdutil.CLITheme().IconWarn())
	_, _ = fmt.Fprintf(p.out, "    model under test: %s\n", model)
	_, _ = fmt.Fprintf(p.out, "    detected:         %s\n", fault)
	_, _ = fmt.Fprintf(p.out, "\n  %s results from this run may be inaccurate: the score reflects the framework\n"+
		"    refusing the model's tool calls, not the model's ability\n", cmdutil.CLITheme().IconWarn())

	if !p.ask(ctx, "Continue benchmarking anyway?") {
		return false
	}
	// Only now, and only once, name what completing the run costs.
	_, _ = fmt.Fprintf(p.out, "\n  %s completing this benchmark will REPLACE the stored scores for: %s\n",
		cmdutil.CLITheme().IconWarn(), strings.Join(erasesModels, ", "))
	_, _ = fmt.Fprintf(p.out, "    the current baseline for those models will be lost, and the faulty\n"+
		"    figures will feed `models recommend` and the router priors\n")
	return p.ask(ctx, "Completing the benchmark will erase current values for these models. Are you sure?")
}

// ask puts one yes/no question, defaulting to NO, reading from the shared reader
// and returning false immediately if ctx is cancelled.
func (p *benchmarkFaultPrompt) ask(ctx context.Context, question string) bool {
	if ctx != nil && ctx.Err() != nil {
		return false
	}
	_, _ = fmt.Fprintf(p.out, "\n  %s [y/N] ", question)
	ch := make(chan string, 1)
	go func() {
		line, _ := p.lines.ReadString('\n')
		ch <- line
	}()
	if ctx == nil {
		line := <-ch
		_, _ = fmt.Fprintln(p.out)
		return strings.HasPrefix(strings.ToLower(strings.TrimSpace(line)), "y")
	}
	select {
	case <-ctx.Done():
		_, _ = fmt.Fprintln(p.out)
		return false
	case line := <-ch:
		_, _ = fmt.Fprintln(p.out)
		return strings.HasPrefix(strings.ToLower(strings.TrimSpace(line)), "y")
	}
}

// compile-time proof this satisfies the orchestrator's channel.
var _ llm.BenchmarkFaultAuthorizer = (*benchmarkFaultPrompt)(nil)
