package tools

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"roboticus/internal/security"
)

func TestGetToolList_ExplainsUnavailableBashOnUnsupportedPlatform(t *testing.T) {
	orig := security.CommandConfinementSupported
	t.Cleanup(func() { security.CommandConfinementSupported = orig })
	security.CommandConfinementSupported = func() bool { return false }

	res, err := (&GetToolListTool{}).Execute(context.Background(), `{}`, &Context{
		ListTools: func(_ string) ([]ToolCatalogEntry, bool) {
			return []ToolCatalogEntry{{Name: "read_file", Description: "Read a file"}}, false
		},
	})
	if err != nil {
		t.Fatalf("GetToolListTool.Execute: %v", err)
	}
	if !strings.Contains(res.Output, "bash is unavailable on this host") {
		t.Fatalf("expected bash unavailability reason in get_tool_list output, got: %q", res.Output)
	}
}

func TestBashTool_UnsupportedPlatformRefusalDoesNotTellModelToChangeSettings(t *testing.T) {
	orig := confineCommand
	t.Cleanup(func() { confineCommand = orig })
	confineCommand = func(_ string, _, _, _, _ []string) (string, []string, []string, error) {
		return "", nil, nil, fmt.Errorf("confine: %w (windows)", security.ErrConfinementUnsupported)
	}

	_, err := (&BashTool{}).Execute(context.Background(), `{"command":"echo hi"}`, &Context{
		Workspace: t.TempDir(),
	})
	if err == nil {
		t.Fatal("expected error when command confinement is unsupported")
	}
	if !strings.Contains(err.Error(), "bash cannot run on this host") {
		t.Fatalf("unexpected error text: %v", err)
	}
	if strings.Contains(err.Error(), "confine_bash") || strings.Contains(err.Error(), "sandbox.") {
		t.Fatalf("model-facing refusal must not instruct the model to change security settings: %v", err)
	}
}
