package browser

import "context"

// Runtime is the browser runtime facade exposed to management/API surfaces.
// Concrete backend selection and action execution remain owned by internal/browser.
type Runtime interface {
	Status() BackendStatus
	Start() error
	Stop() error
	Execute(ctx context.Context, action *BrowserAction) ActionResult
}

var _ Runtime = (*Browser)(nil)
