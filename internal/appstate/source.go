package appstate

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"roboticus/internal/pkgfetch"
)

// InstallByNameOptions installs an app by name, resolving it against a source.
type InstallByNameOptions struct {
	Name         string
	Source       string // archive URL (.tar.gz/.zip) or a local collection directory
	ProfilesRoot string
	Force        bool
	// ValidateToolName is passed through to InstallOptions; see there. nil fails closed.
	ValidateToolName func(string) error
}

// InstallByName resolves an app package by name from Source and materializes it.
// Source is either an http(s) archive URL (the app's subdir is fetched + extracted
// with the shared, guarded fetcher) or a local directory (the collection root, so
// the app package is <Source>/<Name>).
func InstallByName(ctx context.Context, opts InstallByNameOptions) (*InstallResult, error) {
	name := strings.TrimSpace(opts.Name)
	src := strings.TrimSpace(opts.Source)
	if name == "" {
		return nil, fmt.Errorf("app name is required")
	}
	if err := validatePackageName(name); err != nil {
		return nil, err
	}
	if src == "" {
		return nil, fmt.Errorf("no apps source configured (set apps.source)")
	}

	if strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://") {
		dir, cleanup, err := pkgfetch.FetchAndExtract(ctx, src, name, []string{"manifest.toml"})
		if err != nil {
			return nil, fmt.Errorf("fetch app %q from %s: %w", name, src, err)
		}
		defer cleanup()
		return InstallFromDir(ctx, InstallOptions{SourceDir: dir, ProfilesRoot: opts.ProfilesRoot, Force: opts.Force, ValidateToolName: opts.ValidateToolName})
	}

	absSrc, err := filepath.Abs(src)
	if err != nil {
		return nil, fmt.Errorf("resolve source %s: %w", src, err)
	}
	cleanSrc := filepath.Clean(absSrc)
	appDir := filepath.Clean(filepath.Join(cleanSrc, name))
	if !strings.HasPrefix(appDir, cleanSrc+string(filepath.Separator)) {
		return nil, fmt.Errorf("app %q escapes source %s", name, src)
	}
	srcRoot, err := os.OpenRoot(cleanSrc)
	if err != nil {
		return nil, fmt.Errorf("app %q not found under source %s", name, src)
	}
	defer func() { _ = srcRoot.Close() }()
	if _, err := srcRoot.Stat(filepath.Join(name, "manifest.toml")); err != nil {
		return nil, fmt.Errorf("app %q not found under source %s", name, src)
	}
	return InstallFromDir(ctx, InstallOptions{SourceDir: appDir, ProfilesRoot: opts.ProfilesRoot, Force: opts.Force, ValidateToolName: opts.ValidateToolName})
}
