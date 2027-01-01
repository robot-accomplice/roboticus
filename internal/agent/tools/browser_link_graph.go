package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"roboticus/internal/browser"
)

type browserLinkGraphQuerier interface {
	QueryLinkGraph(origin, query string, limit int) []browser.LinkGraphEntry
}

// BrowserLinkGraphTool lets the agent query previously observed pages and links
// recorded by browser_read_page without re-fetching them (read-only, KOP-161).
// Entries are written exclusively by real browser reads; this tool never mutates
// navigation provenance.
type BrowserLinkGraphTool struct{}

func (t *BrowserLinkGraphTool) Name() string { return "browser_link_graph" }

func (t *BrowserLinkGraphTool) Risk() RiskLevel { return RiskSafe }

// ParallelSafe opts this read-only tool into concurrent execution within one model response.
func (t *BrowserLinkGraphTool) ParallelSafe() bool { return true }

func (t *BrowserLinkGraphTool) Description() string {
	return "Query the browser's persisted link graph of URLs and page titles already observed during prior reads, without re-fetching any page. Use this to check whether you have already seen a page for a topic or site before navigating again."
}

func (t *BrowserLinkGraphTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"origin": {
				"type": "string",
				"description": "Optional site host or origin filter (e.g. 'example.com' or 'https://example.com')."
			},
			"query": {
				"type": "string",
				"description": "Optional case-insensitive substring to match against observed URLs and page titles."
			},
			"limit": {
				"type": "integer",
				"description": "Maximum number of entries to return (default 20, max 50)."
			}
		}
	}`)
}

func (t *BrowserLinkGraphTool) Execute(_ context.Context, params string, tctx *Context) (*Result, error) {
	if tctx == nil || tctx.Browser == nil {
		return &Result{Output: "Browser runtime is not enabled.", Source: "builtin"}, nil
	}
	querier, ok := tctx.Browser.(browserLinkGraphQuerier)
	if !ok {
		return &Result{Output: "Browser link graph is not supported by this browser backend.", Source: "builtin"}, nil
	}

	var args struct {
		Origin string `json:"origin"`
		Query  string `json:"query"`
		Limit  int    `json:"limit"`
	}
	if strings.TrimSpace(params) != "" {
		if err := json.Unmarshal([]byte(params), &args); err != nil {
			return nil, fmt.Errorf("invalid browser_link_graph arguments: %w", err)
		}
	}

	entries := querier.QueryLinkGraph(args.Origin, args.Query, args.Limit)
	if len(entries) == 0 {
		return &Result{
			Output:        "No matching observed pages in the browser link graph.",
			Source:        "builtin",
			OutsideAuthor: true,
		}, nil
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Observed pages (%d):\n", len(entries))
	for _, e := range entries {
		tag := "link"
		if e.Visited {
			tag = "visited"
		}
		if e.Title != "" {
			fmt.Fprintf(&b, "- [%s] %s: %s\n", tag, e.Title, e.URL)
		} else {
			fmt.Fprintf(&b, "- [%s] %s\n", tag, e.URL)
		}
	}
	redacted, _ := RedactSecrets(strings.TrimRight(b.String(), "\n"))
	return &Result{
		Output:        redacted,
		Source:        "builtin",
		OutsideAuthor: true,
	}, nil
}
