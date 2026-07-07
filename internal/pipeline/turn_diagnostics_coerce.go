package pipeline

// Type-coercion + map helpers for turn-diagnostics detail bags (map[string]any
// carried on lifecycle events). Split out of turn_diagnostics.go to keep that file
// under the ~500-line responsibility cap.

func cloneDiagnosticMap(in map[string]any) map[string]any {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func diagnosticToString(v any) string {
	s, _ := v.(string)
	return s
}

func diagnosticToInt(v any) int {
	switch x := v.(type) {
	case int:
		return x
	case int64:
		return int(x)
	case float64:
		return int(x)
	default:
		return 0
	}
}

func diagnosticToFloat64(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case int:
		return float64(x)
	case int64:
		return float64(x)
	default:
		return 0
	}
}

func diagnosticMapString(m map[string]any, key string) string {
	if len(m) == 0 {
		return ""
	}
	return diagnosticToString(m[key])
}
