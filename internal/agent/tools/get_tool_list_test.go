package tools

import (
	"context"
	"strings"
	"testing"
)

// get_tool_list is the ACTIVE discovery counterpart to the passive injected catalog.
// With a query, it shows the embedder's ranking and says so. When the embedder
// abstains, it shows the full catalog: on loyd (2026-11-18) a word filter for
// "slack message" hid slack_post_message, so a partial list built from words is
// never the fallback.
func TestGetToolListTool_Execute(t *testing.T) {
	all := []ToolCatalogEntry{
		{Name: "slack_search_messages", Description: "search Slack messages"},
		{Name: "slack_post_message", Description: "post a message to a Slack channel or person"},
	}
	var gotQuery string
	rankedHook := func(query string) ([]ToolCatalogEntry, bool) {
		gotQuery = query
		if query == "" {
			return all, false
		}
		return []ToolCatalogEntry{all[1]}, true
	}
	tool := &GetToolListTool{}

	res, _ := tool.Execute(context.Background(), `{}`, &Context{ListTools: rankedHook})
	if !strings.Contains(res.Output, "slack_search_messages") || !strings.Contains(res.Output, "slack_post_message") {
		t.Fatalf("no-query must list all tools; got %q", res.Output)
	}
	res, _ = tool.Execute(context.Background(), `{"query":"slack message"}`, &Context{ListTools: rankedHook})
	if gotQuery != "slack message" {
		t.Fatalf("the query must reach the ranking hook unchanged; got %q", gotQuery)
	}
	if !strings.Contains(res.Output, "ranked by relevance") || !strings.Contains(res.Output, "slack_post_message") {
		t.Fatalf("a ranked query must show the ranking and say it is ranked; got %q", res.Output)
	}

	abstain := func(string) ([]ToolCatalogEntry, bool) { return all, false }
	res, _ = tool.Execute(context.Background(), `{"query":"slack message"}`, &Context{ListTools: abstain})
	if strings.Contains(res.Output, "ranked by relevance") || !strings.Contains(res.Output, "slack_post_message") {
		t.Fatalf("an abstain must show the full catalog, not claim a ranking; got %q", res.Output)
	}
	// RCA 2026-11-24 (arnold, K2-Horizon-7B, turn b1b21fad): with ranking in ngram_fallback the
	// model sent 18 different queries and got the same 7,537-byte list each time, because the
	// reply did not say its query was dropped. It re-queried until the 900 s turn cap. The reply
	// must say the query was not applied and that another query returns the same list.
	if !strings.Contains(res.Output, `"slack message" was not applied`) || !strings.Contains(res.Output, "same list") {
		t.Fatalf("an abstain on a query must say the query was not applied and re-querying returns the same list; got %q", res.Output)
	}
	res, _ = tool.Execute(context.Background(), `{}`, &Context{ListTools: abstain})
	if strings.Contains(res.Output, "not applied") {
		t.Fatalf("a no-query call has no query to drop; got %q", res.Output)
	}

	res, _ = tool.Execute(context.Background(), `{}`, &Context{})
	if !strings.Contains(res.Output, "unavailable") {
		t.Fatalf("an unwired ListTools must degrade gracefully; got %q", res.Output)
	}
}
