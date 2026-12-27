package core

import "context"

// TurnProgressFunc receives optional, model-authored intermediate status text
// emitted alongside tool calls on long multi-step turns (#441).
type TurnProgressFunc func(ctx context.Context, step int, text string)

type turnProgressKey struct{}

// WithTurnProgress attaches an intermediate progress callback to ctx.
func WithTurnProgress(ctx context.Context, fn TurnProgressFunc) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, turnProgressKey{}, fn)
}

// TurnProgressFromContext returns the progress callback on ctx, or nil.
func TurnProgressFromContext(ctx context.Context) TurnProgressFunc {
	if ctx == nil {
		return nil
	}
	fn, _ := ctx.Value(turnProgressKey{}).(TurnProgressFunc)
	return fn
}
