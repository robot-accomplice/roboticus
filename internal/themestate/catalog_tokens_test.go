package themestate

import (
	"context"
	"testing"
)

// A theme that leaves a token out inherits it from the :root palette, which is the default
// theme. With a light default, a dark catalog theme would show light panels. Every theme the
// page receives must therefore carry every builtin token, and a catalog theme must keep the
// values it was designed against (TokenFallbackThemeID) for the tokens it does not set.
func TestCatalog_EveryThemeCarriesEveryToken(t *testing.T) {
	var fallback ThemeManifest
	for _, b := range BuiltinThemes() {
		if b.ID == TokenFallbackThemeID {
			fallback = b
		}
	}
	if fallback.ID == "" {
		t.Fatalf("TokenFallbackThemeID %q is not a builtin", TokenFallbackThemeID)
	}
	for _, entry := range Catalog(context.Background(), nil) {
		vars, _ := entry["variables"].(map[string]string)
		for k, want := range fallback.Variables {
			got, ok := vars[k]
			if !ok {
				t.Errorf("theme %v does not carry %s", entry["id"], k)
				continue
			}
			if entry["source"] != "builtin" && !setsOwn(entry["id"], k) && got != want {
				t.Errorf("theme %v: %s = %q, want the fallback %q", entry["id"], k, got, want)
			}
		}
	}
}

func setsOwn(id any, k string) bool {
	for _, c := range CatalogThemes() {
		if c.ID == id {
			_, ok := c.Variables[k]
			return ok
		}
	}
	return false
}
