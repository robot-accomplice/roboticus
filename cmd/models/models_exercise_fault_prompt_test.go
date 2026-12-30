package models

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

// TestBenchmarkFaultPrompt_RequiresBothAnswers pins the two-stage decision.
//
// Stage 2 is the load-bearing one and the reason a single "continue?" is not enough. A completed
// run REPLACES the stored scores, so continuing through a run already known to be faulty does not
// merely add an unreliable number -- it destroys the last good baseline and feeds the faulty
// figures to `models recommend` and the router priors. An operator told only "results may be
// inaccurate" would reasonably say yes; one told "this erases what you have" may well not, and
// they are entitled to be asked the second question rather than have it assumed.
func TestBenchmarkFaultPrompt_RequiresBothAnswers(t *testing.T) {
	cases := []struct {
		name    string
		answers string
		want    bool
		why     string
	}{
		{"both yes", "y\ny\n", true, "an operator who accepts the erasure may proceed"},
		{"continue but refuse the erasure", "y\nn\n", false,
			"consenting to continue is NOT consenting to lose the baseline; the second answer decides"},
		{"declines immediately", "n\n", false, "the first no ends it without asking about erasure"},
		{"empty answers default to no", "\n\n", false,
			"the safe action is to stop: a benchmark can be re-run, an overwritten baseline cannot"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			p := newBenchmarkFaultPrompt(strings.NewReader(tc.answers), &out)
			got := p.AuthorizeFaultedRun(context.Background(), "qwen2.5-coder-7b",
				"framework refused this row's tool call(s): denied_sandbox (write_file)",
				[]string{"qwen2.5-coder-7b", "ministral-8b"})
			if got != tc.want {
				t.Fatalf("AuthorizeFaultedRun = %v, want %v -- %s\ntranscript:\n%s",
					got, tc.want, tc.why, out.String())
			}
		})
	}
}

// The prompt must SHOW what it is asking about. A pause that does not name the fault, the model,
// or what stands to be erased asks the operator to decide blind.
func TestBenchmarkFaultPrompt_StatesTheFaultAndTheCost(t *testing.T) {
	var out bytes.Buffer
	p := newBenchmarkFaultPrompt(strings.NewReader("y\nn\n"), &out)
	p.AuthorizeFaultedRun(context.Background(), "qwen2.5-coder-7b",
		"framework refused this row's tool call(s): denied_sandbox (write_file)",
		[]string{"qwen2.5-coder-7b", "ministral-8b"})

	transcript := out.String()
	for _, want := range []string{
		"qwen2.5-coder-7b", // which model was under test
		"denied_sandbox",   // what was actually detected
		"ministral-8b",     // every baseline at risk, not just the faulted model's
		"erase",            // the cost, in the operator's words
	} {
		if !strings.Contains(transcript, want) {
			t.Errorf("the prompt never mentions %q; the operator is being asked to decide blind\n%s",
				want, transcript)
		}
	}
	// The erasure warning must come only AFTER the first yes: leading with it on a run the
	// operator is about to abandon anyway is noise that teaches them to skim.
	if strings.Index(transcript, "Continue benchmarking") > strings.Index(transcript, "will REPLACE the stored scores") {
		t.Error("the erasure warning appeared before the continue question; stage 2 must follow stage 1")
	}
}

type blockingReader struct{ unblock chan struct{} }

func (b blockingReader) Read(_ []byte) (int, error) {
	<-b.unblock
	return 0, context.Canceled
}

func TestBenchmarkFaultPrompt_UnblocksImmediatelyOnContextCancel(t *testing.T) {
	var out bytes.Buffer
	br := blockingReader{unblock: make(chan struct{})}
	defer close(br.unblock)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	p := newBenchmarkFaultPrompt(br, &out)
	if got := p.AuthorizeFaultedRun(ctx, "minicpm", "framework refused tool", []string{"minicpm"}); got {
		t.Fatal("cancelled context must fail closed (false) without hanging on stdin")
	}
}
