package packupdate

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"roboticus/internal/netguard"
	"roboticus/internal/update"
)

// DefaultRepo is the GitHub repository whose pack-v* releases carry the product-knowledge
// pack. Pack releases are cut on their OWN cadence (tag pack-v<pack_version>), independent
// of the code release, so the agent's knowledge can be refreshed without a binary upgrade.
const DefaultRepo = "robot-accomplice/roboticus"

// Options configures a pack update.
type Options struct {
	Repo    string       // owner/repo; defaults to DefaultRepo
	DestDir string       // where the pack is installed (e.g. <ConfigDir>/product-knowledge)
	Client  *http.Client // HTTP client; defaults to a netguard-guarded client
	// FromFile installs a local tarball instead of fetching a release (offline / testing);
	// SHA is then the required checksum.
	FromFile string
	SHA      string
}

// UpdatePack installs the latest published pack (or FromFile) into DestDir and returns the
// previously-installed and newly-installed pack versions. The download is SHA256-verified
// fail-closed and the install is atomic (see InstallFromTarball).
func UpdatePack(ctx context.Context, o Options) (from, to string, err error) {
	from = InstalledVersion(o.DestDir)

	if o.FromFile != "" {
		to, err = InstallFromTarball(o.FromFile, o.SHA, o.DestDir)
		return from, to, err
	}

	client := o.Client
	if client == nil {
		client = netguard.GuardedHTTPClient(60 * time.Second)
	}
	repo := o.Repo
	if repo == "" {
		repo = DefaultRepo
	}

	releasesJSON, err := httpGetBytes(ctx, client, "https://api.github.com/repos/"+repo+"/releases?per_page=30")
	if err != nil {
		return from, "", fmt.Errorf("list pack releases: %w", err)
	}
	tarURL, shaURL, version, err := latestPackAsset(releasesJSON)
	if err != nil {
		return from, "", err
	}

	sha := o.SHA
	if shaURL != "" {
		shaBody, err := httpGetBytes(ctx, client, shaURL)
		if err != nil {
			return from, "", fmt.Errorf("fetch pack checksum: %w", err)
		}
		sha = firstHexToken(string(shaBody))
	}
	if sha == "" {
		return from, "", fmt.Errorf("pack release %s has no checksum; refusing to install unverified", version)
	}

	dl := &update.Downloader{Client: client}
	tarPath, err := dl.Download(ctx, tarURL)
	if err != nil {
		return from, "", fmt.Errorf("download pack: %w", err)
	}
	to, err = InstallFromTarball(tarPath, sha, o.DestDir)
	return from, to, err
}

// latestPackAsset returns the tarball URL, checksum URL, and version of the newest
// pack-v* release in a GitHub /releases response (which is newest-first). Code releases
// (v*) are ignored.
func latestPackAsset(releasesJSON []byte) (tarURL, shaURL, version string, err error) {
	var releases []struct {
		TagName string `json:"tag_name"`
		Assets  []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(releasesJSON, &releases); err != nil {
		return "", "", "", fmt.Errorf("parse releases: %w", err)
	}
	const prefix = "pack-v"
	for _, r := range releases {
		if !strings.HasPrefix(r.TagName, prefix) {
			continue
		}
		for _, a := range r.Assets {
			switch {
			case strings.HasSuffix(a.Name, ".tar.gz.sha256"):
				shaURL = a.URL
			case strings.HasSuffix(a.Name, ".tar.gz"):
				tarURL = a.URL
			}
		}
		if tarURL == "" {
			return "", "", "", fmt.Errorf("pack release %s has no .tar.gz asset", r.TagName)
		}
		return tarURL, shaURL, strings.TrimPrefix(r.TagName, prefix), nil
	}
	return "", "", "", fmt.Errorf("no pack-v* release found")
}

func firstHexToken(s string) string {
	for _, f := range strings.Fields(s) {
		return f // the checksum file is "<hex>  <name>"; the hex is the first token
	}
	return ""
}

func httpGetBytes(ctx context.Context, client *http.Client, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: status %d", url, resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 8<<20))
}
