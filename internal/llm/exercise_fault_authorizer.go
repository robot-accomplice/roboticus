// Code organization: part of package llm, split from exercise_models_run.go (~500-line cap).
// The benchmark's decision channel back to whoever is driving the run.
package llm

import "context"

// BenchmarkFaultAuthorizer decides what a benchmark run does after it detects that the FRAMEWORK,
// not the model, produced a row's outcome.
//
// NIL MEANS UNATTENDED, and that is the whole point of the interface. A cron trigger, a CI job or
// a scripted sweep has nobody to ask, so the run continues and records what it measured rather
// than blocking forever on a decision that will never be made. This mirrors SpendAuthorizer,
// which makes the same distinction for the daily inference ceiling, and agent.UserInformer, which
// makes it for the ReAct turn ceiling.
//
// Why a run needs to be stopped and asked at all: completing a benchmark REPLACES the model's
// stored scores. Continuing through a run known to be faulty does not merely produce one bad
// number -- it destroys the last good baseline and bakes the fault into `models recommend` and
// the router priors. Measured twice on Qwen2.5-Coder-7B CODING: 0.76 (2026-07-29) -> 0.21
// (2026-08-04) -> 0.061 (2026-08-05), where neither collapse measured the model and each
// overwrote the figure before it.
type BenchmarkFaultAuthorizer interface {
	// AuthorizeFaultedRun reports whether the run may continue after a framework fault.
	//
	// Implementations are expected to put the decision to the operator and block on the answer.
	// Returning false abandons benchmarking so the stored baseline survives.
	//
	// It is called at most ONCE PER RUN, not once per row and not once per model: a framework
	// fault is a property of the environment, and asking again for each row it touches would
	// train the operator to dismiss the prompt without reading it. The orchestrator owns that
	// guarantee; implementations may assume they are asked once.
	//
	// fault is the reason attributed to the row that triggered detection, model is the model
	// under test when it fired, and erasesModels names every model whose stored baseline this run
	// would replace if it completes. Implementations MUST surface that erasure: the cost of
	// continuing is the loss of prior evidence, not merely an unreliable new figure.
	AuthorizeFaultedRun(ctx context.Context, model, fault string, erasesModels []string) bool
}

// benchmarkFaultAuthorizerKey carries a per-run authorizer on the context.
type benchmarkFaultAuthorizerKey struct{}

// WithBenchmarkFaultAuthorizer attaches the decision channel for THIS run.
//
// Per-run rather than per-process for the same reason WithSpendAuthorizer is: one binary serves
// an attended CLI invocation and an unattended cron sweep, and "who can be asked" is a property
// of the run, not of the exerciser. Passing nil leaves the context unchanged, so an unattended
// caller simply never installs one and the run proceeds exactly as it did before this existed.
func WithBenchmarkFaultAuthorizer(ctx context.Context, auth BenchmarkFaultAuthorizer) context.Context {
	if auth == nil {
		return ctx
	}
	return context.WithValue(ctx, benchmarkFaultAuthorizerKey{}, auth)
}

func benchmarkFaultAuthorizerFromContext(ctx context.Context) BenchmarkFaultAuthorizer {
	if ctx == nil {
		return nil
	}
	auth, _ := ctx.Value(benchmarkFaultAuthorizerKey{}).(BenchmarkFaultAuthorizer)
	return auth
}

// ErrBenchmarkAbandoned is returned by ExerciseModels when the operator, having been told the run
// hit a framework fault, chose to abandon it.
//
// It is an error rather than a quiet early return so the caller does NOT treat the partial run as
// a completed one. That distinction is the whole safety property: a run that completes replaces
// the stored baseline, and an abandoned run must leave it standing.
var ErrBenchmarkAbandoned = benchmarkAbandonedError{}

type benchmarkAbandonedError struct{}

func (benchmarkAbandonedError) Error() string {
	return "benchmark abandoned: a framework fault was detected and the operator chose not to continue"
}

// authorizeFaultedBenchmarkRun puts the framework fault to whoever is driving the run.
//
// Unattended (no authorizer installed) keeps today's behaviour exactly: the run continues and
// records what it measured. That is deliberate rather than lenient -- a cron sweep has nobody to
// ask, and blocking it forever on an unanswerable question would be a worse failure than the one
// being reported. The row itself still carries its FrameworkFault either way, so an unattended
// run is not silent about what happened, it merely cannot stop to ask.
func authorizeFaultedBenchmarkRun(ctx context.Context, req ExerciseRequest, model, fault string) bool {
	auth := benchmarkFaultAuthorizerFromContext(ctx)
	if auth == nil {
		return true
	}
	return auth.AuthorizeFaultedRun(ctx, model, fault, append([]string(nil), req.Models...))
}
