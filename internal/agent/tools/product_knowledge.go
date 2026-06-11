package tools

import (
	"context"
	"encoding/json"
	"strings"

	"roboticus/internal/productknowledge"
)

type ProductKnowledgeTool struct {
	service *productknowledge.Service
}

func NewProductKnowledgeTool(service *productknowledge.Service) *ProductKnowledgeTool {
	return &ProductKnowledgeTool{service: service}
}

func (t *ProductKnowledgeTool) Name() string { return "search_roboticus_product_knowledge" }

func (t *ProductKnowledgeTool) Description() string {
	return "Search source-backed Roboticus product documentation. Use only when the user's request asks about Roboticus setup, configuration, interfaces, integrations, troubleshooting, release behavior, or product capabilities."
}

func (t *ProductKnowledgeTool) Risk() RiskLevel { return RiskSafe }

func (t *ProductKnowledgeTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"query": {
				"type": "string",
				"description": "The complete user request or focused Roboticus product question to search against source-backed documentation."
			},
			"limit": {
				"type": "integer",
				"description": "Maximum number of source documents to cite.",
				"minimum": 1,
				"maximum": 10
			}
		},
		"required": ["query"]
	}`)
}

func (t *ProductKnowledgeTool) Execute(_ context.Context, params string, _ *Context) (*Result, error) {
	if t == nil || t.service == nil {
		return &Result{Output: "Source-backed Roboticus product knowledge is unavailable in this runtime.", Source: "builtin"}, nil
	}
	var args struct {
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}
	if err := json.Unmarshal([]byte(params), &args); err != nil {
		return &Result{Output: "invalid arguments: " + err.Error(), Source: "builtin"}, nil
	}
	if strings.TrimSpace(args.Query) == "" {
		return &Result{Output: "query is required", Source: "builtin"}, nil
	}
	limit := args.Limit
	if limit <= 0 {
		limit = 5
	}
	if limit > 10 {
		limit = 10
	}
	return &Result{Output: t.service.SourceSummaryFor(args.Query, limit), Source: "builtin"}, nil
}
