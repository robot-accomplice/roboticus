package llm

import (
	"encoding/json"
	"fmt"
)

var openAICompatibleTopLevelDisallowedSchemaKeywords = map[string]struct{}{
	"allOf": {},
	"anyOf": {},
	"enum":  {},
	"not":   {},
	"oneOf": {},
}

func normalizeOpenAICompatibleToolDefs(tools []ToolDef) ([]ToolDef, error) {
	if len(tools) == 0 {
		return nil, nil
	}

	normalized := make([]ToolDef, len(tools))
	for i, tool := range tools {
		normalized[i] = tool
		params, err := normalizeOpenAICompatibleToolParameters(tool.Function.Parameters)
		if err != nil {
			return nil, fmt.Errorf("normalize schema for tool %q: %w", tool.Function.Name, err)
		}
		normalized[i].Function.Parameters = params
	}
	return normalized, nil
}

func normalizeOpenAICompatibleToolParameters(raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 {
		return json.RawMessage(`{"properties":{},"type":"object"}`), nil
	}

	var schema map[string]any
	if err := json.Unmarshal(raw, &schema); err != nil {
		return nil, err
	}
	if schema == nil {
		schema = map[string]any{}
	}

	for keyword := range openAICompatibleTopLevelDisallowedSchemaKeywords {
		delete(schema, keyword)
	}

	properties, hasProperties := schema["properties"]
	if !hasProperties {
		properties = map[string]any{}
		schema["properties"] = properties
		delete(schema, "required")
	}
	if _, ok := properties.(map[string]any); !ok {
		schema["properties"] = map[string]any{}
		delete(schema, "required")
	}
	schema["type"] = "object"

	encoded, err := json.Marshal(schema)
	if err != nil {
		return nil, err
	}
	return encoded, nil
}
