package core

import (
	"embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/rs/zerolog/log"
)

//go:embed theme_assets/*
//go:embed theme_assets/**/*
var bundledThemeAssets embed.FS

// ThemeDir returns the base directory for installed themes.
func ThemeDir() string {
	return filepath.Join(ConfigDir(), "themes")
}

// ThemeAssetDir returns the directory for a specific theme's files.
func ThemeAssetDir(themeID string) string {
	return filepath.Join(ThemeDir(), themeID)
}

// ThemeTextureEntry describes a texture for WriteThemeManifest/DownloadThemeTextures.
type ThemeTextureEntry struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
	Tile  bool   `json:"tile,omitempty"`
}

func validateThemeSegment(segment, label string) error {
	if segment == "" || segment == "." || segment == ".." || strings.Contains(segment, "..") || strings.ContainsAny(segment, `/\`) {
		return fmt.Errorf("invalid %s: %q", label, segment)
	}
	return nil
}

// WriteThemeManifest writes arbitrary JSON to a theme's manifest.json, creating
// the theme directory and textures subdirectory if needed.
func WriteThemeManifest(themeID string, manifestJSON []byte) error {
	if err := validateThemeSegment(themeID, "theme id"); err != nil {
		return err
	}
	absBase, err := filepath.Abs(ThemeDir())
	if err != nil {
		return fmt.Errorf("resolve theme dir: %w", err)
	}
	dir, err := filepath.Abs(ThemeAssetDir(themeID))
	if err != nil || !strings.HasPrefix(dir, absBase+string(filepath.Separator)) {
		return fmt.Errorf("invalid theme id: %q", themeID)
	}
	texturesDir, err := filepath.Abs(filepath.Join(dir, "textures"))
	if err != nil || !strings.HasPrefix(texturesDir, absBase+string(filepath.Separator)) {
		return fmt.Errorf("invalid theme textures dir")
	}
	if err := os.MkdirAll(texturesDir, 0o755); err != nil {
		return fmt.Errorf("create theme dir: %w", err)
	}
	manifestPath, err := filepath.Abs(filepath.Join(dir, "manifest.json"))
	if err != nil || !strings.HasPrefix(manifestPath, absBase+string(filepath.Separator)) {
		return fmt.Errorf("invalid theme manifest path")
	}
	return os.WriteFile(manifestPath, manifestJSON, 0o644)
}

// URLFetcher fetches a URL and writes its body to localPath. Implementations
// live outside core so core carries no net/http dependency; DownloadThemeTextures
// receives one to materialize URL-based textures.
type URLFetcher func(url, localPath string) error

// DownloadThemeTextures materializes URL-based or bundled textures into the
// theme's textures/ dir. Returns updated texture entries with Kind="file" and
// local filename as Value. URL-based textures are fetched via fetchURL, which
// the caller supplies so core stays free of net/http.
func DownloadThemeTextures(themeID string, textures map[string]ThemeTextureEntry, fetchURL URLFetcher) (map[string]ThemeTextureEntry, error) {
	if err := validateThemeSegment(themeID, "theme id"); err != nil {
		return textures, err
	}
	absBase, err := filepath.Abs(ThemeDir())
	if err != nil {
		return textures, fmt.Errorf("resolve theme dir: %w", err)
	}
	dir, err := filepath.Abs(filepath.Join(ThemeAssetDir(themeID), "textures"))
	if err != nil || !strings.HasPrefix(dir, absBase+string(filepath.Separator)) {
		return textures, fmt.Errorf("invalid theme id: %q", themeID)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return textures, err
	}

	result := make(map[string]ThemeTextureEntry, len(textures))
	for name, tex := range textures {
		if tex.Kind != "url" && tex.Kind != "bundled" {
			result[name] = tex
			continue
		}
		if err := validateThemeSegment(name, "texture name"); err != nil {
			return textures, err
		}
		filename := textureFilename(name, tex.Value)
		localPath, err := filepath.Abs(filepath.Join(dir, filename))
		if err != nil || !strings.HasPrefix(localPath, dir+string(filepath.Separator)) {
			return textures, fmt.Errorf("invalid texture path for %q", name)
		}

		switch tex.Kind {
		case "url":
			log.Info().Str("theme", themeID).Str("texture", name).Str("url", tex.Value).Msg("downloading theme texture")
			if fetchURL == nil {
				return textures, fmt.Errorf("download texture %s: no URL fetcher provided", name)
			}
			if err := fetchURL(tex.Value, localPath); err != nil {
				return textures, fmt.Errorf("download texture %s: %w", name, err)
			}
		case "bundled":
			log.Info().Str("theme", themeID).Str("texture", name).Str("asset", tex.Value).Msg("materializing bundled theme texture")
			if err := copyBundledThemeAsset(tex.Value, localPath); err != nil {
				return textures, fmt.Errorf("materialize bundled texture %s: %w", name, err)
			}
		}

		result[name] = ThemeTextureEntry{Kind: "file", Value: filename, Tile: tex.Tile}
		log.Info().Str("theme", themeID).Str("texture", name).Str("file", filename).Msg("texture downloaded")
	}

	return result, nil
}

func textureFilename(name, source string) string {
	base := filepath.Base(strings.TrimSpace(source))
	ext := strings.ToLower(filepath.Ext(base))
	switch ext {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif":
		return name + ext
	default:
		return name + ".jpg"
	}
}

func bundledThemeAssetPath(rel string) (string, error) {
	clean := filepath.ToSlash(filepath.Clean(strings.TrimSpace(rel)))
	if clean == "." || clean == "" || strings.HasPrefix(clean, "../") || strings.Contains(clean, "/../") || filepath.IsAbs(clean) {
		return "", fmt.Errorf("invalid bundled asset path")
	}
	return "theme_assets/" + clean, nil
}

func copyBundledThemeAsset(rel, localPath string) error {
	absBase, err := filepath.Abs(ThemeDir())
	if err != nil {
		return fmt.Errorf("resolve theme dir: %w", err)
	}
	absLocal, err := filepath.Abs(localPath)
	if err != nil || !strings.HasPrefix(absLocal, absBase+string(filepath.Separator)) {
		return fmt.Errorf("invalid texture output path")
	}
	data, err := ReadBundledThemeAsset(rel)
	if err != nil {
		return err
	}
	return os.WriteFile(absLocal, data, 0o644)
}

// ReadBundledThemeAsset returns the bytes for a bundled theme asset.
func ReadBundledThemeAsset(rel string) ([]byte, error) {
	assetPath, err := bundledThemeAssetPath(rel)
	if err != nil {
		return nil, err
	}
	data, err := bundledThemeAssets.ReadFile(assetPath)
	if err != nil {
		return nil, fmt.Errorf("read bundled theme asset %s: %w", rel, err)
	}
	return data, nil
}

// MarshalThemeManifest is a convenience for callers that need JSON bytes.
func MarshalThemeManifest(v any) ([]byte, error) {
	return json.MarshalIndent(v, "", "  ")
}
