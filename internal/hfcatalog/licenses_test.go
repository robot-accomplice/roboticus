package hfcatalog

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestIsPermissiveLicense(t *testing.T) {
	for _, ok := range []string{"apache-2.0", "MIT", " mit ", "bsd-3-clause", "isc"} {
		if !IsPermissiveLicense(ok) {
			t.Errorf("%q should be permissive", ok)
		}
	}
	for _, bad := range []string{"", "llama2", "gpl-3.0", "cc-by-nc-4.0", "gemma", "other"} {
		if IsPermissiveLicense(bad) {
			t.Errorf("%q must NOT be permissive", bad)
		}
	}
}

func TestLicenseFromTags(t *testing.T) {
	if got := licenseFromTags([]string{"gguf", "License:Apache-2.0", "text-generation"}); got != "apache-2.0" {
		t.Errorf("license from tags = %q, want apache-2.0", got)
	}
	if got := licenseFromTags([]string{"gguf", "region:us"}); got != "" {
		t.Errorf("no license tag must return empty, got %q", got)
	}
}

// Search must carry the clean-license guarantee: only permissive-license models are
// returned, each with License populated; restrictive and untagged models are dropped.
func TestSearch_FiltersToPermissiveLicenses(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"id": "org/clean-apache", "downloads": 100, "tags": []string{"gguf", "license:apache-2.0"}},
			{"id": "org/restrictive", "downloads": 999, "tags": []string{"gguf", "license:llama2"}},
			{"id": "org/untagged", "downloads": 50, "tags": []string{"gguf"}},
			{"id": "org/mit", "downloads": 10, "tags": []string{"gguf", "license:MIT"}},
		})
	}))
	defer srv.Close()
	orig := apiModels
	apiModels = srv.URL
	defer func() { apiModels = orig }()

	got, err := Search(context.Background(), srv.Client(), "qwen", 24)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 permissive results, got %d: %+v", len(got), got)
	}
	byRepo := map[string]string{}
	for _, m := range got {
		byRepo[m.Repo] = m.License
	}
	if byRepo["org/clean-apache"] != "apache-2.0" || byRepo["org/mit"] != "mit" {
		t.Errorf("permissive models missing or wrong license: %+v", byRepo)
	}
	if _, ok := byRepo["org/restrictive"]; ok {
		t.Error("a restrictive-license (llama2) model must be filtered out")
	}
	if _, ok := byRepo["org/untagged"]; ok {
		t.Error("an untagged-license model must be filtered out (guarantee requires a known permissive license)")
	}
}
