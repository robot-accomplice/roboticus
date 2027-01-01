//go:build soak

package tools

import (
	"context"
	"testing"
	"time"

	"roboticus/internal/calendarruntime"
	"roboticus/internal/core"
	"roboticus/internal/llm"
)

func sidecarEmbeddingClient(t *testing.T, ctx context.Context) *llm.EmbeddingClient {
	t.Helper()
	ec := llm.NewEmbeddingClient(llm.SidecarProvider(llm.SidecarPortFromEnv(llm.EnvEmbedderPort, llm.DefaultSidecarPort)))
	if err := llm.ValidateSidecarEmbeddings(ctx, ec); err != nil {
		t.Skipf("bundled embedder unreachable (%v); run under `roboticus models embedder-check --hold --`", err)
	}
	return ec
}

// loydConnectorRegistry registers the real connector tools (their real
// names and descriptions) that loyd exposed in session eaca08bc.
func loydConnectorRegistry() *Registry {
	reg := NewRegistry()
	var all []Tool
	all = append(all, NewSlackReadTools(nil, core.SlackModeUser)...)
	all = append(all, NewSlackWriteTools(nil)...)
	all = append(all, NewCalendarTools(nil, calendarruntime.Settings{})...)
	all = append(all,
		&SearchMailTool{}, &ReadMailTool{}, &MoveMailTool{}, &ArchiveMailTool{},
		&ListMailFoldersTool{}, &SendEmailTool{}, &DraftEmailTool{}, &EmailInboxTool{},
		NewWebSearchTool("", ""), NewHTTPFetchTool(),
		&GetToolListTool{}, &RequestToolsTool{},
	)
	for _, tool := range all {
		reg.Register(tool)
	}
	return reg
}

// TestRankCatalogSoak_LoydSlackReplay replays the two loyd requests that
// failed on 2026-11-18. In both, the send tool existed but the model never
// saw it and told the user no messaging tool was available.
func TestRankCatalogSoak_LoydSlackReplay(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	ec := sidecarEmbeddingClient(t, ctx)
	reg := loydConnectorRegistry()
	if err := reg.EmbedDescriptors(ctx, ec); err != nil {
		t.Fatalf("embed descriptors: %v", err)
	}

	for _, query := range []string{
		"slack message", // the model's get_tool_list query
		"Please message Zack and let him know we're still working out some issues.", // the 12:32 user prompt
	} {
		got, ranked := RankCatalog(ctx, reg, ec, query, ToolCatalogRankLimit)
		if !ranked {
			t.Fatalf("%q: semantic embedder must rank", query)
		}
		names := make([]string, len(got))
		found := false
		for i, e := range got {
			names[i] = e.Name
			found = found || e.Name == "slack_post_message"
		}
		t.Logf("%q -> %v", query, names)
		if !found {
			t.Errorf("%q: slack_post_message not in top %d: %v", query, ToolCatalogRankLimit, names)
		}
	}
}
