// Code organization: part of package api, split from ws.go by responsibility to honor the ~500-line cap.
package api

import "encoding/json"

func stringSliceFromAny(value any) []string {
	switch typed := value.(type) {
	case []string:
		return typed
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func stringFromPatch(patch map[string]any, key string) string {
	value, _ := patch[key].(string)
	return value
}

func intFromPatch(patch map[string]any, key string) (int, bool) {
	switch value := patch[key].(type) {
	case int:
		return value, true
	case float64:
		return int(value), true
	case json.Number:
		n, err := value.Int64()
		return int(n), err == nil
	default:
		return 0, false
	}
}

func optionalStringFromPatch(patch map[string]any, key string) *string {
	value, ok := patch[key]
	if !ok || value == nil {
		return nil
	}
	if str, ok := value.(string); ok {
		return &str
	}
	return nil
}

func optionalBoolFromPatch(patch map[string]any, key string) *bool {
	value, ok := patch[key]
	if !ok || value == nil {
		return nil
	}
	if b, ok := value.(bool); ok {
		return &b
	}
	return nil
}

func int64FromPatch(patch map[string]any, key string) (int64, bool) {
	value, ok := patch[key]
	if !ok || value == nil {
		return 0, false
	}
	switch typed := value.(type) {
	case int64:
		return typed, true
	case int:
		return int64(typed), true
	case float64:
		return int64(typed), true
	default:
		return 0, false
	}
}
