package pipeline_test

import (
	"context"

	"roboticus/internal/pipeline"
	"roboticus/internal/session"
)

var _ pipeline.ToolExecutor = (*mockToolExecutor)(nil)

// mockToolExecutor is a test double for pipeline.ToolExecutor.
type mockToolExecutor struct {
	RunLoopFunc func(ctx context.Context, session *session.Session) (string, int, error)
}

func (m *mockToolExecutor) RunLoop(ctx context.Context, session *session.Session) (string, int, error) {
	if m.RunLoopFunc != nil {
		return m.RunLoopFunc(ctx, session)
	}
	return "mock response", 1, nil
}
