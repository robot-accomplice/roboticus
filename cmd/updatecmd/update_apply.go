// Code organization: this file is part of package updatecmd, split from
// update.go by responsibility to honor the ~500-line file cap.

package updatecmd

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/productknowledge"
	"roboticus/internal/update"
	"strings"
)

func safeSkillPath(baseDir, name string) bool {
	if strings.Contains(name, "..") || filepath.IsAbs(name) {
		return false
	}
	cleanBase := filepath.Clean(baseDir)
	full := filepath.Clean(filepath.Join(cleanBase, name))
	return full == cleanBase || strings.HasPrefix(full, cleanBase+string(os.PathSeparator))
}

// applyProvidersUpdate writes the registry's providers.toml only when the
// caller explicitly asks for a refresh OR there is no local copy yet.
//
// Design principle (set 2026-04-15 after the v1.0.5 incident): SHA
// verification is appropriate for IMMUTABLE downloaded artifacts — the
// binary, plugin archives, theme bundles. It is NOT appropriate for living
// configuration the user edits — providers.toml, skills/*.md. Once a user
// adds an API key, changes a tier, or adds a custom provider, the local
// hash will diverge from the registry's by design. Force-overwriting on
// every `roboticus upgrade all` would silently destroy that customization;
// SHA-locking it would surface a "checksum mismatch" failure that's just
// noise (the file is supposed to drift).
//
// Behavior matrix:
//
//	refreshConfig=false, local file exists  → SKIP download entirely.
//	                                           No fetch, no SHA check, no
//	                                           error. Print preservation
//	                                           notice. Returns changed=false.
//	refreshConfig=false, local file missing → FRESH INSTALL: download +
//	                                           verify + write. SHA check
//	                                           is meaningful here because
//	                                           there is no user content to
//	                                           clobber.
//	refreshConfig=true                       → ALWAYS download + verify +
//	                                           write, overwriting any local
//	                                           edits. The caller passing
//	                                           refreshConfig=true is the
//	                                           user opting in.
//
// SHA verification only fires on the download paths (cases 2 and 3); the
// preservation path skips it entirely so a stale registry SHA can't break
// a customized install.
func applyProvidersUpdate(ctx context.Context, registryURL, configPath string, refreshConfig bool) (bool, error) {
	path := providersLocalPath(configPath)
	if !refreshConfig {
		if _, err := os.Stat(path); err == nil {
			fmt.Printf("Provider config preserved at %s (use --refresh-config to overwrite from registry).\n", path)
			return false, nil
		}
	}

	manifest, err := FetchRegistryManifest(ctx, registryURL)
	if err != nil {
		return false, err
	}
	remoteURL := registryBaseURL(registryURL) + "/" + strings.TrimPrefix(manifest.Packs.Providers.Path, "/")
	// Symmetric narration with the binary update path, which prints
	// "Downloading roboticus-darwin-arm64..." before the fetch. Without
	// this, a checksum-mismatch failure right after the binary's
	// "Checksum verified." line reads as if the same verification flipped
	// outcome — they are actually two separate verifications against two
	// separate sources of truth.
	cmdutil.PrintStep("Downloading provider pack from %s", remoteURL)
	content, err := fetchText(ctx, remoteURL)
	if err != nil {
		return false, err
	}
	hash := BytesSHA256([]byte(content))
	if manifest.Packs.Providers.SHA256 != "" && !strings.EqualFold(hash, manifest.Packs.Providers.SHA256) {
		// Self-describing mismatch error: surface the URL fetched, the
		// hash the registry manifest declared, and the hash actually
		// computed from the downloaded bytes. An operator hitting this
		// can decide in one read whether the registry is publishing a
		// stale manifest or the download is being mutated in transit,
		// without needing to re-run curl by hand.
		return false, fmt.Errorf("provider pack checksum mismatch: url=%s expected=%s received=%s",
			remoteURL, manifest.Packs.Providers.SHA256, hash)
	}
	fmt.Println("Provider pack checksum verified.")

	if data, err := os.ReadFile(path); err == nil && BytesSHA256(data) == hash {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return false, err
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		return false, err
	}

	state, err := loadUpdateState()
	if err != nil {
		return false, err
	}
	state.LastCheck = nowRFC3339()
	state.RegistryURL = registryURL
	state.InstalledContent.Providers = &contentRecord{
		Version:     manifest.Version,
		SHA256:      hash,
		InstalledAt: state.LastCheck,
	}
	return true, saveUpdateState(state)
}

// applySkillsUpdate applies the same fresh-install + opt-in-refresh
// principle as applyProvidersUpdate, but per-file: each skill manifest
// entry is independently preserved (when a local copy exists and the
// caller didn't pass refreshConfig) or refreshed (fresh install or
// explicit refresh).
//
// A user can have authored their own custom skill files under the same
// directory, intermixed with registry-published ones. The per-file
// preservation path makes sure those custom skills are never observed by
// the upgrade pipeline at all — we only look at filenames the manifest
// declares, and even those we leave alone unless they're missing or the
// caller asked for a refresh.
//
// SHA verification semantics match providers: only fires on download
// paths (fresh install or refresh), never on the preservation path.
func applySkillsUpdate(ctx context.Context, registryURL, configPath string, refreshConfig bool) (bool, error) {
	manifest, err := FetchRegistryManifest(ctx, registryURL)
	if err != nil {
		return false, err
	}
	dir := skillsLocalDir(configPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, err
	}

	state, err := loadUpdateState()
	if err != nil {
		return false, err
	}
	baseURL := registryBaseURL(registryURL)
	fileHashes := map[string]string{}
	if state.InstalledContent.Skills != nil {
		for name, hash := range state.InstalledContent.Skills.Files {
			fileHashes[name] = hash
		}
	}

	// Tally counts so we can emit one summary line at the end rather
	// than narrating every single skill file. Per-file narration would
	// flood the operator's terminal on first install (manifests can list
	// dozens of skills); the summary keeps the signal without losing
	// observability.
	downloaded, cached, preserved, changed, err := downloadSkillFiles(ctx, manifest.Packs.Skills, dir, baseURL, refreshConfig, fileHashes)
	if err != nil {
		return false, err
	}

	// Symmetric end-of-step narration with the providers-pack
	// "Provider pack checksum verified." line. Quiet on no-op runs
	// (nothing downloaded AND nothing newly cached AND nothing
	// preserved) so subsequent re-runs don't spam the operator with
	// redundant chatter.
	switch {
	case downloaded == 0 && preserved == 0 && cached == 0:
		// no-op
	case downloaded == 0 && preserved > 0:
		fmt.Printf("Skills preserved (%d file(s) kept; use --refresh-config to overwrite from registry).\n", preserved)
	case downloaded == 0:
		fmt.Printf("Skill pack already current (%d files cached).\n", cached)
	case cached == 0 && preserved == 0:
		cmdutil.PrintOK("Skill pack updated: %d file(s) downloaded and verified", downloaded)
	default:
		cmdutil.PrintOK("Skill pack updated: %d downloaded, %d cached, %d preserved", downloaded, cached, preserved)
	}

	state.LastCheck = nowRFC3339()
	state.RegistryURL = registryURL
	state.InstalledContent.Skills = &skillsRecord{
		Version:     manifest.Version,
		Files:       fileHashes,
		InstalledAt: state.LastCheck,
	}
	return changed, saveUpdateState(state)
}

func applyProductKnowledgeUpdate(ctx context.Context, registryURL string, refreshConfig bool) (bool, error) {
	manifest, err := FetchRegistryManifest(ctx, registryURL)
	if err != nil {
		return false, err
	}
	pack := manifest.Packs.ProductKnowledge
	if pack == nil || strings.TrimSpace(pack.Path) == "" {
		return false, nil
	}

	state, err := loadUpdateState()
	if err != nil {
		return false, err
	}
	root := productKnowledgeLocalRoot()
	if !refreshConfig && state.InstalledContent.ProductKnowledge != nil &&
		state.InstalledContent.ProductKnowledge.Version == manifest.Version &&
		strings.TrimSpace(state.InstalledContent.ProductKnowledge.SHA256) != "" {
		if _, err := os.Stat(filepath.Join(root, productknowledge.ManifestRelativePath)); err == nil {
			cmdutil.PrintNote("Product knowledge pack already at version %s", manifest.Version)
			return false, nil
		}
	}

	remoteURL := registryBaseURL(registryURL) + "/" + strings.TrimPrefix(pack.Path, "/")
	cmdutil.PrintStep("Downloading product knowledge pack from %s", remoteURL)
	archivePath, err := downloadFile(ctx, remoteURL)
	if err != nil {
		return false, err
	}
	defer func() { _ = os.Remove(archivePath) }()

	hash, _, err := fileSHA256(archivePath)
	if err != nil {
		return false, err
	}
	if pack.SHA256 != "" && !strings.EqualFold(hash, pack.SHA256) {
		return false, fmt.Errorf("product knowledge pack checksum mismatch: url=%s expected=%s received=%s",
			remoteURL, pack.SHA256, hash)
	}

	parent := filepath.Dir(root)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return false, err
	}
	tmp, err := os.MkdirTemp(parent, ".product-knowledge-*")
	if err != nil {
		return false, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	if err := extractTarGz(archivePath, tmp); err != nil {
		return false, err
	}
	if _, err := productknowledge.NewService(tmp); err != nil {
		return false, fmt.Errorf("validate product knowledge pack: %w", err)
	}
	if err := os.RemoveAll(root); err != nil {
		return false, err
	}
	if err := os.Rename(tmp, root); err != nil {
		return false, err
	}

	state.LastCheck = nowRFC3339()
	state.RegistryURL = registryURL
	state.InstalledContent.ProductKnowledge = &contentRecord{
		Version:     manifest.Version,
		SHA256:      hash,
		InstalledAt: state.LastCheck,
	}
	if err := saveUpdateState(state); err != nil {
		return false, err
	}
	fmt.Println("Product knowledge pack updated and verified.")
	return true, nil
}

// extractTarGz unpacks a product-knowledge pack (data files, mode 0o644) into
// destRoot via the shared internal/update extractor.
func extractTarGz(archivePath, destRoot string) error {
	e := update.Extractor{Kind: "product knowledge", Mode: func(string) fs.FileMode { return 0o644 }}
	return e.TarGz(archivePath, destRoot)
}

// downloadSkillFiles fetches each skill file in the pack, honoring the
// preservation and already-cached fast paths, and updates fileHashes in
// place. Returns per-category tallies and whether any file was written.
// Extracted from applySkillsUpdate (~120-line cap).
func downloadSkillFiles(ctx context.Context, pack SkillPack, dir, baseURL string, refreshConfig bool, fileHashes map[string]string) (downloaded, cached, preserved int, changed bool, err error) {
	for name, expectedHash := range pack.Files {
		if !safeSkillPath(dir, name) {
			return 0, 0, 0, false, fmt.Errorf("unsafe skill path %q", name)
		}
		path := filepath.Join(dir, name)

		// Preservation path: a local copy exists and the caller did not
		// request a refresh. Skip the download entirely so user edits
		// are never observed (and therefore never flagged as drift).
		// We deliberately do NOT recompute the local hash here — that
		// would defeat the purpose of treating the file as user-owned.
		if !refreshConfig {
			if _, statErr := os.Stat(path); statErr == nil {
				preserved++
				if existing, ok := fileHashes[name]; ok && existing != "" {
					// keep prior recorded hash unchanged
				} else {
					// First-seen preserved file: stash the manifest's
					// expected hash as a soft reference so the state
					// file still tells operators which version was the
					// most recent registry-known version of this file.
					fileHashes[name] = expectedHash
				}
				continue
			}
		}

		// Already-cached path: local copy exists AND its bytes match
		// the manifest's expected hash exactly. This still applies on
		// refreshConfig runs — re-downloading bytes that already match
		// would be wasted work, and it also avoids a noisy "downloaded
		// X" message when nothing actually changed.
		if data, err := os.ReadFile(path); err == nil && strings.EqualFold(BytesSHA256(data), expectedHash) {
			fileHashes[name] = expectedHash
			cached++
			continue
		}

		remoteURL := baseURL + "/" + strings.TrimPrefix(pack.Path, "/") + name
		content, err := fetchText(ctx, remoteURL)
		if err != nil {
			return 0, 0, 0, false, err
		}
		hash := BytesSHA256([]byte(content))
		if expectedHash != "" && !strings.EqualFold(hash, expectedHash) {
			// Self-describing mismatch error matches the providers-pack
			// shape: skill name, URL, expected hash, received hash.
			// Anyone debugging the registry needs all four to confirm
			// whether the manifest is stale or the file was mutated in
			// transit.
			return 0, 0, 0, false, fmt.Errorf("skill %s checksum mismatch: url=%s expected=%s received=%s",
				name, remoteURL, expectedHash, hash)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return 0, 0, 0, false, err
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			return 0, 0, 0, false, err
		}
		fileHashes[name] = hash
		downloaded++
		changed = true
	}
	return downloaded, cached, preserved, changed, nil
}
