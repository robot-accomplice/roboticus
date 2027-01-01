package themestate

import (
	"context"
	"testing"

	"roboticus/internal/testutil"
)

// catalogThemes is a package-level template that must survive being installed.
//
// ThemeManifest.Textures is a MAP, so copying the struct out of the catalog (`theme = t` in
// InstallCatalogTheme) shares the map with the global -- and CatalogThemes()' `append(nil, ...)` is
// a shallow slice copy, so it does not defend against this either. DownloadThemeTextures then
// writes results back through that alias, rewriting the GLOBAL's texture Kind from "bundled" to
// "file" for the life of the process.
//
// The consequence is production, not cosmetic: after the first install of any bundled/url-textured
// catalog theme, core.DownloadThemeTextures sees a Kind it does not recognise as needing
// materialisation, takes its fast-exit, and copies NO texture file. A later reinstall -- or an
// install into a freshly-created ~/.roboticus -- silently produces a theme with a missing texture.
func TestInstallCatalogTheme_DoesNotCorruptCatalogGlobal(t *testing.T) {
	const themeID = "psychedelic-freakout-marble"

	bodyKind := func() string {
		for _, th := range CatalogThemes() {
			if th.ID == themeID {
				return th.Textures["body"].Kind
			}
		}
		t.Fatalf("catalog theme %q not found", themeID)
		return ""
	}

	if got := bodyKind(); got != "bundled" {
		t.Fatalf("precondition: catalog body texture Kind = %q, want %q", got, "bundled")
	}

	testutil.SetHome(t, t.TempDir())
	store := testutil.TempStore(t)
	if _, err := InstallCatalogTheme(context.Background(), store, nil, themeID); err != nil {
		t.Fatalf("install: %v", err)
	}

	if got := bodyKind(); got != "bundled" {
		t.Errorf("installing corrupted the catalog GLOBAL: body texture Kind = %q, want %q.\n"+
			"Every later install of this theme now skips materialising the texture, so the theme "+
			"installs with no texture file at all.", got, "bundled")
	}
}

// CatalogThemes/BuiltinThemes advertise defensive copies. They must actually BE defensive: a
// caller that mutates what it was handed must not be able to reach back into the package globals.
//
// `append([]ThemeManifest(nil), ...)` copied the SLICE only, so every returned manifest still
// aliased the globals' Variables/Textures maps and Fonts slice. catalogMu made that look safe while
// serialising nothing that mattered -- a caller mutating an aliased map races every reader holding
// the read lock.
func TestThemeAccessors_ReturnDeeplyIndependentCopies(t *testing.T) {
	for _, tc := range []struct {
		name string
		get  func() []ThemeManifest
	}{
		{"CatalogThemes", CatalogThemes},
		{"BuiltinThemes", BuiltinThemes},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first := tc.get()
			for i := range first {
				for k := range first[i].Variables {
					first[i].Variables[k] = "MUTATED"
				}
				for k := range first[i].Textures {
					first[i].Textures[k] = ThemeTexture{Kind: "MUTATED"}
				}
				for j := range first[i].Fonts {
					first[i].Fonts[j] = "MUTATED"
				}
			}

			for _, m := range tc.get() {
				for k, v := range m.Variables {
					if v == "MUTATED" {
						t.Fatalf("%s: mutating a returned manifest corrupted the global (variable %q)", tc.name, k)
					}
				}
				for k, tex := range m.Textures {
					if tex.Kind == "MUTATED" {
						t.Fatalf("%s: mutating a returned manifest corrupted the global (texture %q)", tc.name, k)
					}
				}
				for _, f := range m.Fonts {
					if f == "MUTATED" {
						t.Fatalf("%s: mutating a returned manifest corrupted the global (font)", tc.name)
					}
				}
			}
		})
	}
}
