package catalog

import (
	"strings"
	"testing"
)

func TestByName_AliasesAndDefault(t *testing.T) {
	cases := map[string]string{
		"":            "huggingface",
		"huggingface": "huggingface",
		"HF":          "huggingface",
		"huggingbay":  "huggingbay",
		"Hugging-Bay": "huggingbay",
		"bay":         "huggingbay",
		"hb":          "huggingbay",
	}
	for in, want := range cases {
		src, err := ByName(in, nil)
		if err != nil {
			t.Fatalf("ByName(%q): %v", in, err)
		}
		if src.Name() != want {
			t.Errorf("ByName(%q).Name() = %q, want %q", in, src.Name(), want)
		}
	}
}

func TestByName_Unknown(t *testing.T) {
	_, err := ByName("modelscope", nil)
	if err == nil {
		t.Fatal("ByName(unknown) = nil error, want error")
	}
	// The error names the offending source and lists valid ones (operator-actionable).
	if !strings.Contains(err.Error(), "modelscope") || !strings.Contains(err.Error(), "huggingbay") {
		t.Errorf("error %q should name the bad source and list valid sources", err.Error())
	}
}
