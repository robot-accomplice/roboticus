// Browser backend abstraction.
//
// Enables pluggable browser backends — the native CDP implementation and
// external CLI tools (e.g., agent-browser) both implement this interface.
//
// The interface operates at the BrowserAction level: callers dispatch actions
// without knowing whether they're executed via CDP WebSocket, an external
// process, or a mock.
//

package browser

import "context"

// Backend is a pluggable browser backend that can execute BrowserAction variants.
//
// Implementations:
//   - CdpBackend — native Chrome DevTools Protocol (existing Browser behavior)
//   - AgentBrowserBackend — external agent-browser CLI with --json mode
type Backend interface {
	// Execute performs a browser action and returns the result.
	Execute(ctx context.Context, action *BrowserAction) ActionResult

	// Name returns a human-readable backend name for provenance/logging.
	Name() string

	// IsAvailable reports whether the backend is currently available.
	IsAvailable() bool
}
