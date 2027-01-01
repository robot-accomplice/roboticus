package themestate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/httpx"
)

var (
	ErrInvalidThemeRequest = errors.New("invalid theme request")
	ErrThemeNotFound       = errors.New("theme not found")
	ErrBuiltinTheme        = errors.New("builtin theme cannot be uninstalled")
)

type ThemeTexture struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
	Tile  bool   `json:"tile,omitempty"`
}

// Theme font scopes.
const (
	FontScopeAll      = "all"
	FontScopeHeadline = "headline"
)

type ThemeManifest struct {
	ID          string                  `json:"id"`
	Name        string                  `json:"name"`
	Description string                  `json:"description"`
	Author      string                  `json:"author"`
	Swatch      string                  `json:"swatch"`
	Variables   map[string]string       `json:"variables"`
	Source      string                  `json:"source"`
	Textures    map[string]ThemeTexture `json:"textures,omitempty"`
	Fonts       []string                `json:"fonts,omitempty"`
	// FontScope says where the first font applies: FontScopeAll (the default, also when empty)
	// or FontScopeHeadline for display faces that are unreadable as body text.
	FontScope string `json:"font_scope,omitempty"`
	Thumbnail string `json:"thumbnail,omitempty"`
	Version   string `json:"version,omitempty"`
}

func InstalledThemeIDs(ctx context.Context, store *db.Store) map[string]bool {
	installed := make(map[string]bool)
	if store == nil {
		return installed
	}
	rows, err := db.NewRouteQueries(store).ListInstalledThemeIDs(ctx)
	if err != nil {
		return installed
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			installed[id] = true
		}
	}
	return installed
}

func FindThemeByID(ctx context.Context, store *db.Store, id string) (ThemeManifest, bool) {
	for _, t := range builtinThemes {
		if t.ID == id {
			return t, true
		}
	}
	installed := InstalledThemeIDs(ctx, store)
	for _, t := range catalogThemes {
		if t.ID == id && installed[id] {
			return t, true
		}
	}
	// Any other installed theme (e.g. an app-bundled custom theme) is resolved
	// from its stored JSON content, so resolution isn't limited to the catalog.
	if t, ok := installedThemeManifest(ctx, store, id); ok {
		return t, true
	}
	return ThemeManifest{}, false
}

// installedThemeManifest loads an installed theme's manifest from its stored JSON
// content in the profile/instance DB.
func installedThemeManifest(ctx context.Context, store *db.Store, id string) (ThemeManifest, bool) {
	if store == nil {
		return ThemeManifest{}, false
	}
	content, err := db.NewRouteQueries(store).GetThemeContent(ctx, id)
	if err != nil || strings.TrimSpace(content) == "" {
		return ThemeManifest{}, false
	}
	var t ThemeManifest
	if json.Unmarshal([]byte(content), &t) != nil {
		return ThemeManifest{}, false
	}
	if strings.TrimSpace(t.ID) == "" {
		t.ID = id
	}
	return t, true
}

func Catalog(ctx context.Context, store *db.Store) []map[string]any {
	installed := InstalledThemeIDs(ctx, store)
	themes := make([]map[string]any, 0, len(builtinThemes)+len(catalogThemes))
	for _, t := range builtinThemes {
		themes = append(themes, catalogEntry(t, t.Source == "builtin" || installed[t.ID]))
	}
	for _, t := range catalogThemes {
		themes = append(themes, catalogEntry(t, installed[t.ID]))
	}
	return themes
}

func CatalogOnly(ctx context.Context, store *db.Store) []map[string]any {
	installed := InstalledThemeIDs(ctx, store)
	themes := make([]map[string]any, 0, len(catalogThemes))
	for _, t := range catalogThemes {
		entry := catalogEntry(t, installed[t.ID])
		entry["version"] = t.Version
		themes = append(themes, entry)
	}
	return themes
}

func catalogEntry(t ThemeManifest, installed bool) map[string]any {
	entry := map[string]any{
		"id": t.ID, "name": t.Name, "description": t.Description,
		"author": t.Author, "swatch": t.Swatch, "source": t.Source,
		"installed": installed,
	}
	if len(t.Variables) > 0 {
		entry["variables"] = completeTokens(t)
	}
	if len(t.Textures) > 0 {
		entry["textures"] = ResolveTextureURLs(t.ID, t.Textures)
	}
	if len(t.Fonts) > 0 {
		entry["fonts"] = t.Fonts
	}
	if t.FontScope != "" {
		entry["font_scope"] = t.FontScope
	}
	return entry
}

// InstallCatalogTheme installs a catalog theme. cfg supplies the texture size cap
// (multimodal.max_image_size_bytes); nil means the default config.
func InstallCatalogTheme(ctx context.Context, store *db.Store, cfg *core.Config, id string) (ThemeManifest, error) {
	if strings.TrimSpace(id) == "" {
		return ThemeManifest{}, fmt.Errorf("%w: id required", ErrInvalidThemeRequest)
	}
	var theme ThemeManifest
	found := false
	for _, t := range catalogThemes {
		if t.ID == id {
			// clone, not `theme = t`: a struct copy aliases the global's maps/slice, so anything
			// downstream that writes to theme.Textures/Variables/Fonts rewrites the CATALOG itself.
			theme = t.clone()
			found = true
			break
		}
	}
	if !found {
		return ThemeManifest{}, ErrThemeNotFound
	}
	if len(theme.Textures) > 0 {
		if err := DownloadThemeTextures(ctx, id, &theme, themeTextureMaxBytes(cfg)); err != nil {
			log.Warn().Err(err).Str("theme", id).Msg("texture download failed (theme installed without textures)")
		}
	}
	if err := WriteThemeManifest(id, theme); err != nil {
		log.Warn().Err(err).Str("theme", id).Msg("manifest write failed")
	}
	content, err := json.Marshal(theme)
	if err != nil {
		return ThemeManifest{}, fmt.Errorf("encode theme: %w", err)
	}
	if err := db.NewRouteQueries(store).InstallTheme(ctx, id, theme.Name, string(content)); err != nil {
		return ThemeManifest{}, err
	}
	theme.Textures = ResolveTextureURLs(id, theme.Textures)
	return theme, nil
}

func UninstallCatalogTheme(ctx context.Context, store *db.Store, id string) error {
	if strings.TrimSpace(id) == "" {
		return fmt.Errorf("%w: id required", ErrInvalidThemeRequest)
	}
	for _, t := range builtinThemes {
		if t.ID == id {
			return ErrBuiltinTheme
		}
	}
	return db.NewRouteQueries(store).UninstallTheme(ctx, id)
}

func ActiveTheme(ctx context.Context, store *db.Store) ThemeManifest {
	themeID := DefaultThemeID
	if store != nil {
		var stored string
		if db.NewRouteQueries(store).GetIdentityValue(ctx, "active_theme").Scan(&stored) == nil {
			themeID = stored
		}
	}
	if t, ok := FindThemeByID(ctx, store, themeID); ok {
		return t
	}
	return builtinThemes[0]
}

func SetActiveTheme(ctx context.Context, store *db.Store, themeID string) error {
	if strings.TrimSpace(themeID) == "" {
		return fmt.Errorf("%w: theme_id required", ErrInvalidThemeRequest)
	}
	if _, ok := FindThemeByID(ctx, store, themeID); !ok {
		return ErrThemeNotFound
	}
	return db.NewRouteQueries(store).SetActiveThemeID(ctx, themeID)
}

func WriteThemeManifest(themeID string, manifest ThemeManifest) error {
	data, err := core.MarshalThemeManifest(manifest)
	if err != nil {
		return fmt.Errorf("marshal manifest: %w", err)
	}
	return core.WriteThemeManifest(themeID, data)
}

// themeTextureMaxBytes is the size cap for one downloaded texture: textures are images, so the
// operator's image size limit applies.
func themeTextureMaxBytes(cfg *core.Config) int64 {
	if cfg == nil || cfg.Multimodal.MaxImageSizeBytes <= 0 {
		return core.DefaultConfig().Multimodal.MaxImageSizeBytes
	}
	return cfg.Multimodal.MaxImageSizeBytes
}

func DownloadThemeTextures(ctx context.Context, themeID string, manifest *ThemeManifest, maxBytes int64) error {
	coreTextures := make(map[string]core.ThemeTextureEntry, len(manifest.Textures))
	for name, tex := range manifest.Textures {
		coreTextures[name] = core.ThemeTextureEntry{Kind: tex.Kind, Value: tex.Value, Tile: tex.Tile}
	}
	fetch := func(url, localPath string) error {
		return downloadThemeTextureFile(ctx, url, localPath, maxBytes)
	}
	updated, err := core.DownloadThemeTextures(themeID, coreTextures, fetch)
	if err != nil {
		return err
	}
	// Build a FRESH map instead of writing back through manifest.Textures.
	//
	// Callers hand us a manifest copied out of a shared template -- catalogThemes, whose entries
	// InstallCatalogTheme copies BY VALUE. A struct copy shares the map, so writing into
	// manifest.Textures here mutated the package GLOBAL in place, permanently rewriting its texture
	// Kind from "bundled" to "file" for the life of the process. Every later install of that theme
	// then hit core.DownloadThemeTextures' fast-exit for unrecognised Kinds and materialised NO
	// texture file -- installing the theme with its texture silently missing.
	//
	// Fixed here, at the single mutating write, rather than by cloning at the copy site: this
	// function must not mutate its caller's input map, whoever the caller is. Cloning at one call
	// site would leave the same trap armed for the next one.
	resolved := make(map[string]ThemeTexture, len(updated))
	for name, tex := range updated {
		resolved[name] = ThemeTexture{Kind: tex.Kind, Value: tex.Value, Tile: tex.Tile}
	}
	manifest.Textures = resolved
	return nil
}

// themeTextureClient fetches catalog textures through the egress guard. It has no overall
// timeout: the install's context bounds the request, and CopyLimited bounds the body.
var themeTextureClient = httpx.GuardedHTTPClient(0)

// downloadThemeTextureFile fetches a URL texture and writes it to localPath.
// It is the net/http-backed URLFetcher passed to core.DownloadThemeTextures so
// the net/http dependency lives here, not in core.
//
// The URLs come from the built-in catalog, but the download still goes through the egress guard,
// follows the caller's context, and refuses a body over maxBytes: a slow or oversized host must
// not hang a theme install or fill the disk.
func downloadThemeTextureFile(ctx context.Context, url, localPath string, maxBytes int64) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := themeTextureClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != 200 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	f, err := os.Create(localPath)
	if err != nil {
		return err
	}
	if err := httpx.CopyLimited(f, resp.Body, maxBytes); err != nil {
		_ = f.Close()
		_ = os.Remove(localPath)
		return err
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("finalize: %w", err)
	}
	return nil
}

type TextureAsset struct {
	Path        string
	Data        []byte
	ContentType string
	Found       bool
}

func ResolveTextureAsset(themeID, filename string) (TextureAsset, error) {
	if strings.Contains(filename, "..") || strings.Contains(themeID, "..") {
		return TextureAsset{}, fmt.Errorf("%w: invalid path", ErrInvalidThemeRequest)
	}
	path := filepath.Join(core.ThemeAssetDir(themeID), "textures", filename)
	if _, err := os.Stat(path); err == nil {
		return TextureAsset{Path: path, Found: true}, nil
	}
	data, err := core.ReadBundledThemeAsset(filepath.ToSlash(filepath.Join(themeID, filename)))
	if err == nil {
		return TextureAsset{Data: data, ContentType: mime.TypeByExtension(strings.ToLower(filepath.Ext(filename))), Found: true}, nil
	}
	return TextureAsset{}, nil
}

func ServeTextureAsset(w http.ResponseWriter, r *http.Request, asset TextureAsset) {
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	if asset.Path != "" {
		http.ServeFile(w, r, asset.Path)
		return
	}
	if asset.ContentType != "" {
		w.Header().Set("Content-Type", asset.ContentType)
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(asset.Data)
}

func ResolveTextureURLs(themeID string, textures map[string]ThemeTexture) map[string]ThemeTexture {
	resolved := make(map[string]ThemeTexture, len(textures))
	for name, tex := range textures {
		switch tex.Kind {
		case "file":
			resolved[name] = ThemeTexture{
				Kind:  "css",
				Value: fmt.Sprintf("url(/api/themes/%s/textures/%s)", themeID, tex.Value),
				Tile:  tex.Tile,
			}
		case "bundled":
			resolved[name] = ThemeTexture{
				Kind:  "css",
				Value: fmt.Sprintf("url(/api/themes/%s/textures/%s)", themeID, filepath.Base(tex.Value)),
				Tile:  tex.Tile,
			}
		case "url":
			resolved[name] = ThemeTexture{
				Kind:  "css",
				Value: fmt.Sprintf("url(%s)", tex.Value),
				Tile:  tex.Tile,
			}
		default:
			resolved[name] = tex
		}
	}
	return resolved
}

// TokenFallbackThemeID is the builtin whose values fill each token a non-builtin theme does
// not set. Catalog and installed themes were drawn on top of this palette when it was the
// default, so they keep its values and look the same after the default changes.
const TokenFallbackThemeID = "ai-purple"

// completeTokens returns the theme's variables with every builtin token it leaves out filled
// from TokenFallbackThemeID. Without this, a dark catalog theme would take its missing tokens
// from the default palette, which may be light.
func completeTokens(t ThemeManifest) map[string]string {
	if t.Source == "builtin" {
		return t.Variables
	}
	out := make(map[string]string, len(t.Variables))
	for _, b := range builtinThemes {
		if b.ID == TokenFallbackThemeID {
			for k, v := range b.Variables {
				out[k] = v
			}
		}
	}
	for k, v := range t.Variables {
		out[k] = v
	}
	return out
}
