package pipeline

import "errors"

// TurnError carries the session and turn a failed pipeline run belonged to.
//
// WHY: on the failure path Run returns a nil Outcome, so the identifiers needed to find out what the
// turn actually DID were discarded at exactly the moment they mattered most. A caller holding only
// "context deadline exceeded" cannot ask the database which tools ran, whether any of them committed
// a side effect, or what the agent had achieved before it stopped. That is the Rule 14 shape: the
// failure surface recorded nothing about itself.
//
// It is additive. Callers that only check `err != nil` are unaffected; callers that need the ids
// reach them with errors.As, and Unwrap keeps every existing errors.Is against the underlying error
// working unchanged.
type TurnError struct {
	SessionID string
	TurnID    string
	Err       error
}

func (e *TurnError) Error() string { return e.Err.Error() }
func (e *TurnError) Unwrap() error { return e.Err }

// TurnIdentity returns the session and turn a pipeline error belonged to, if it carries them.
// ok=false means the run failed before a session existed (validation, injection defense, dedup),
// in which case there is no turn to inspect and nothing can have been committed by it.
func TurnIdentity(err error) (sessionID, turnID string, ok bool) {
	var te *TurnError
	if !errors.As(err, &te) || te.SessionID == "" {
		return "", "", false
	}
	return te.SessionID, te.TurnID, true
}

// annotateTurnError attaches the identity to a failing run. It is applied in one place -- a deferred
// wrap in Run -- rather than at each `return nil, err`, so a stage added later is covered without
// anyone remembering to annotate it.
func annotateTurnError(err error, sessionID, turnID string) error {
	if err == nil || sessionID == "" {
		return err
	}
	var already *TurnError
	if errors.As(err, &already) {
		return err
	}
	return &TurnError{SessionID: sessionID, TurnID: turnID, Err: err}
}
