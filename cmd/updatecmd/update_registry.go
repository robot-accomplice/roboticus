// Code organization: this file is part of package updatecmd, split from
// update.go by responsibility to honor the ~500-line file cap.

package updatecmd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
)

func registryBaseURL(manifestURL string) string {
	if idx := strings.LastIndex(manifestURL, "/"); idx >= 0 {
		return manifestURL[:idx]
	}
	return manifestURL
}

func BytesSHA256(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func FetchRegistryManifest(ctx context.Context, manifestURL string) (RegistryManifest, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, manifestURL, nil)
	if err != nil {
		return RegistryManifest{}, err
	}
	resp, err := UpdateHTTPClient.Do(req)
	if err != nil {
		return RegistryManifest{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return RegistryManifest{}, fmt.Errorf("registry manifest returned %s", resp.Status)
	}
	var manifest RegistryManifest
	if err := json.NewDecoder(resp.Body).Decode(&manifest); err != nil {
		return RegistryManifest{}, err
	}
	if manifest.Version == "" {
		return RegistryManifest{}, fmt.Errorf("registry manifest missing version")
	}
	return manifest, nil
}

func fetchText(ctx context.Context, url string) (string, error) {
	path, err := downloadFile(ctx, url)
	if err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(path) }()
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func checkForUpdate(ctx context.Context, currentVersion string) (LatestRelease, bool, error) {
	rel, err := fetchReleaseFromURL(ctx, updateCheckURL)
	if err != nil {
		return LatestRelease{}, false, err
	}
	normalizedCurrent := normalizeVersion(currentVersion)
	normalizedLatest := normalizeVersion(rel.TagName)
	upToDate := normalizedCurrent != "dev" && compareVersions(normalizedCurrent, normalizedLatest) >= 0
	return rel, upToDate, nil
}

// fetchReleaseFromURL fetches and decodes a single GitHub release object from a
// release API URL (the "latest" endpoint or a by-tag endpoint), applying the
// HTMLURL/tag_name normalization both callers rely on.
func fetchReleaseFromURL(ctx context.Context, releaseURL string) (LatestRelease, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, releaseURL, nil)
	if err != nil {
		return LatestRelease{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := UpdateHTTPClient.Do(req)
	if err != nil {
		return LatestRelease{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return LatestRelease{}, fmt.Errorf("release lookup failed at %s: %s", releaseURL, resp.Status)
	}
	var rel LatestRelease
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return LatestRelease{}, err
	}
	if rel.HTMLURL == "" {
		rel.HTMLURL = updateReleasesURL
	}
	if rel.TagName == "" {
		return LatestRelease{}, fmt.Errorf("release response missing tag_name")
	}
	return rel, nil
}

// fetchReleaseByTag resolves a specific release by version tag. The version may
// be supplied with or without a leading "v".
func fetchReleaseByTag(ctx context.Context, version string) (LatestRelease, error) {
	tag := strings.TrimSpace(version)
	if tag == "" {
		return LatestRelease{}, fmt.Errorf("version is required")
	}
	if !strings.HasPrefix(tag, "v") {
		tag = "v" + tag
	}
	rel, err := fetchReleaseFromURL(ctx, fmt.Sprintf(updateReleaseTagURLFormat, tag))
	if err != nil {
		return LatestRelease{}, fmt.Errorf("resolving release %s: %w", tag, err)
	}
	return rel, nil
}

// resolveTargetRelease returns the release to install. With an empty pinned
// version it resolves the latest release and whether the running build is
// already at or beyond it. With an explicit pinned version it resolves that
// exact tag and always reports not-up-to-date: an explicit --version is a
// deliberate "install this", including a reinstall of the same version or a
// downgrade — matching install.sh --version.
func resolveTargetRelease(ctx context.Context, currentVersion, pinnedVersion string) (LatestRelease, bool, error) {
	if strings.TrimSpace(pinnedVersion) == "" {
		return checkForUpdate(ctx, currentVersion)
	}
	rel, err := fetchReleaseByTag(ctx, pinnedVersion)
	if err != nil {
		return LatestRelease{}, false, err
	}
	return rel, false, nil
}
