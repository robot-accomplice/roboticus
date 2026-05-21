package tools

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestNormalizationFactory_NormalizeToolCall_Identity(t *testing.T) {
	f := NewNormalizationFactory()
	got := f.NormalizeToolCall(ToolCallNormalizationInput{
		ToolName:     "query_table",
		RawArguments: `{"table":"sessions"}`,
	})
	if got.Disposition != NormalizationNoTransformNeeded {
		t.Fatalf("disposition = %s", got.Disposition)
	}
	if got.Transformer != "identity_structured_args" {
		t.Fatalf("transformer = %s", got.Transformer)
	}
}

func TestNormalizationFactory_NormalizeToolCall_QuotedStructuredJSON(t *testing.T) {
	f := NewNormalizationFactory()
	got := f.NormalizeToolCall(ToolCallNormalizationInput{
		ToolName:     "query_table",
		RawArguments: `"{\"table\":\"sessions\"}"`,
	})
	if got.Disposition != NormalizationQualifiedTransform {
		t.Fatalf("disposition = %s", got.Disposition)
	}
	if got.Arguments != `{"table":"sessions"}` {
		t.Fatalf("arguments = %q", got.Arguments)
	}
}

func TestNormalizationFactory_NormalizeToolCall_EmbeddedJSONObject(t *testing.T) {
	f := NewNormalizationFactory()
	got := f.NormalizeToolCall(ToolCallNormalizationInput{
		ToolName:     "query_table",
		RawArguments: `{"table": "sessions, "filters": {}{"table": "sessions", "filters": {}}`,
	})
	if got.Disposition != NormalizationQualifiedTransform {
		t.Fatalf("disposition = %s", got.Disposition)
	}
	if got.Transformer != "embedded_json_object" {
		t.Fatalf("transformer = %s", got.Transformer)
	}
	if got.Arguments != `{"table": "sessions", "filters": {}}` {
		t.Fatalf("arguments = %q", got.Arguments)
	}
}

func TestNormalizationFactory_NormalizeToolCall_NoQualifiedTransformer(t *testing.T) {
	f := NewNormalizationFactory()
	got := f.NormalizeToolCall(ToolCallNormalizationInput{
		ToolName:     "query_table",
		RawArguments: `table=sessions limit=10`,
	})
	if got.Disposition != NormalizationNoQualifiedTransformer {
		t.Fatalf("disposition = %s", got.Disposition)
	}
}

func TestNormalizationFactory_NormalizeToolResult_FilteredText(t *testing.T) {
	f := NewNormalizationFactory()
	got := f.NormalizeToolResult(ToolResultNormalizationInput{
		ToolName: "bash",
		Result: &Result{
			Output: "line one\nline one\n█████ 92%\nline two\n",
			Source: "builtin",
		},
	})
	if got.Disposition != NormalizationQualifiedTransform {
		t.Fatalf("disposition = %s", got.Disposition)
	}
	if got.Result == nil {
		t.Fatal("expected normalized result")
	}
	if got.Result.Output != "line one\nline two" {
		t.Fatalf("output = %q", got.Result.Output)
	}
}

func TestNormalizationFactory_NormalizeToolResult_RedactsHiddenBrowserArtifacts(t *testing.T) {
	f := NewNormalizationFactory()
	got := f.NormalizeToolResult(ToolResultNormalizationInput{
		ToolName: "browser_snapshot",
		Result: &Result{
			Output: "### Page\n- Page URL: https://example.com/\n- Page Title: Example Domain\n- Console: 1 errors, 0 warnings\n### Events\n- New console entries: .playwright-mcp/console-2026-05-20T18-38-45-146Z.log#L1\n",
			Source: "mcp",
		},
	})
	if got.Disposition != NormalizationQualifiedTransform {
		t.Fatalf("disposition = %s", got.Disposition)
	}
	if got.Result == nil {
		t.Fatal("expected normalized result")
	}
	if strings.Contains(got.Result.Output, ".playwright-mcp") {
		t.Fatalf("hidden browser artifact leaked into model-visible output: %q", got.Result.Output)
	}
	if !strings.Contains(got.Result.Output, "Page URL: https://example.com/") {
		t.Fatalf("source URL was not preserved: %q", got.Result.Output)
	}
	if !strings.Contains(got.Result.Output, "Console: 1 errors, 0 warnings") {
		t.Fatalf("console fact was not preserved: %q", got.Result.Output)
	}
	var metadata struct {
		ModelVisibleRedactions []string `json:"model_visible_redactions"`
	}
	if err := json.Unmarshal(got.Result.Metadata, &metadata); err != nil {
		t.Fatalf("metadata json: %v; raw=%s", err, got.Result.Metadata)
	}
	if len(metadata.ModelVisibleRedactions) != 1 || metadata.ModelVisibleRedactions[0] != "browser_console_artifact" {
		t.Fatalf("redactions = %#v", metadata.ModelVisibleRedactions)
	}
}
