package themestate

import (
	"regexp"
	"testing"
)

// An unquoted CSS url() may not hold quotes, white space or parentheses; with any of them
// the browser drops the whole background declaration with no error. The AI Purple noise
// texture shipped that way and never drew.
var unquotedURL = regexp.MustCompile(`url\(([^"'][^)]*)\)`)

func TestThemeTextureURLsParseAsCSS(t *testing.T) {
	bad := regexp.MustCompile(`['"\s(]`)
	for _, th := range append(BuiltinThemes(), CatalogThemes()...) {
		for slot, tex := range th.Textures {
			for _, m := range unquotedURL.FindAllStringSubmatch(tex.Value, -1) {
				if bad.MatchString(m[1]) {
					t.Errorf("theme %s texture %s: unquoted url() holds a quote, space or parenthesis: %.60q", th.ID, slot, m[1])
				}
			}
		}
	}
}
