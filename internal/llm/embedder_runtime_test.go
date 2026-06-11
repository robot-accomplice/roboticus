package llm

import "testing"

func TestParseOllamaVersion_FromAPI(t *testing.T) {
	v, err := parseOllamaVersionJSON([]byte(`{"version":"0.30.6"}`))
	if err != nil || v != "0.30.6" {
		t.Fatalf("got %q err=%v, want 0.30.6", v, err)
	}
}

func TestParseOllamaVersion_Missing(t *testing.T) {
	if _, err := parseOllamaVersionJSON([]byte(`{}`)); err == nil {
		t.Fatalf("expected error for missing version")
	}
}
