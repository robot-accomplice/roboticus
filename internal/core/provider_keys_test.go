package core

import (
	"reflect"
	"testing"
)

func TestCanonicalProviderKeystoreName_NormalizesProviderAliases(t *testing.T) {
	tests := map[string]string{
		"venice":                  "venice_api_key",
		"VENICE_API_KEY":          "venice_api_key",
		"Venice_Api_Key":          "venice_api_key",
		"keystore:VENICE_API_KEY": "venice_api_key",
		"provider_key:Venice":     "provider_key:venice",
		"openrouter_api_key":      "openrouter_api_key",
	}
	for in, want := range tests {
		if got := CanonicalProviderKeystoreName(in); got != want {
			t.Fatalf("CanonicalProviderKeystoreName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestProviderKeyLookupNames_OrdersExplicitCanonicalAndLegacy(t *testing.T) {
	got := ProviderKeyLookupNames("venice", "VENICE_API_KEY")
	want := []string{"venice_api_key", "VENICE_API_KEY", "provider_key:venice"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("lookup names = %#v, want %#v", got, want)
	}
}

func TestProviderKeyLookupNames_PreservesExplicitCustomReferences(t *testing.T) {
	got := ProviderKeyLookupNames("openai", "keystore:custom_secret")
	want := []string{"custom_secret_api_key", "custom_secret", "openai_api_key", "provider_key:openai"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("lookup names = %#v, want %#v", got, want)
	}
}
