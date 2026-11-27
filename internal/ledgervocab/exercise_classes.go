package ledgervocab

// ExerciseInfraFailureClasses are result_class values marking a row as an infrastructure/
// transport/guard failure (or a withheld, non-evaluable response) rather than scorable model
// output. Rows in this set are excluded from the scorecard so provider outages and rejected
// responses never count as model quality evidence.
//
// THIS IS THE SINGLE SOURCE OF TRUTH for that set. The SQL scorecard in internal/db and the
// efficacy predicate in internal/llm both derive from this list rather than keeping their own
// copy. It previously WAS a separate hand-maintained copy, and it silently fell four classes
// behind -- model_not_found, forced_tool_choice_unsupported, parse_empty_choices and
// max_turns_exceeded were excluded in memory but AVERAGED IN by the SQL scorecard, so a
// provider-contract bug scored a good model 0.00 on a whole intent, hard-failed it in
// `models recommend`, and got baked into the router priors by reseed-baselines -- while the
// display surface showed nothing wrong. Add new excluded classes HERE and nowhere else.
var ExerciseInfraFailureClasses = []string{
	"transport_error", "provider_timeout", "provider_unreachable",
	"model_unavailable", "invalid_request", "provider_server_error",
	"provider_selection_failure", "runner_failure", "validity_ambiguous",
	"provider_authentication_failure", "provider_credit_exhausted",
	"provider_circuit_open", "response_rejected",
	"model_not_found", "forced_tool_choice_unsupported",
	"parse_empty_choices", "max_turns_exceeded",
	// The grading host lacked the coding toolchain. Excluded for exactly the reason named above:
	// otherwise a missing `go` binary scores every CODING row 0.00 and is baked into the priors.
	"coding_toolchain_unavailable",
}
