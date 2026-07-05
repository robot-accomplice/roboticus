package packupdate

import "testing"

// latestPackAsset must pick the NEWEST pack-v* release (GitHub returns releases
// newest-first), ignore code releases (v*), and return that release's tarball + sha URLs
// and the pack version parsed from the tag.
func TestLatestPackAsset_PicksNewestPackReleaseAndIgnoresCodeReleases(t *testing.T) {
	releasesJSON := []byte(`[
	  {"tag_name":"pack-v1.4.0.2","assets":[
	     {"name":"product-knowledge-1.4.0.2.tar.gz","browser_download_url":"https://x/pk-2.tar.gz"},
	     {"name":"product-knowledge-1.4.0.2.tar.gz.sha256","browser_download_url":"https://x/pk-2.sha256"}]},
	  {"tag_name":"v1.4.0","assets":[{"name":"roboticus-1.4.0-linux-amd64.tar.gz","browser_download_url":"https://x/code.tar.gz"}]},
	  {"tag_name":"pack-v1.4.0.1","assets":[
	     {"name":"product-knowledge-1.4.0.1.tar.gz","browser_download_url":"https://x/pk-1.tar.gz"}]}
	]`)
	tarURL, shaURL, version, err := latestPackAsset(releasesJSON)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if version != "1.4.0.2" {
		t.Fatalf("version = %q, want 1.4.0.2 (newest pack release, code release ignored)", version)
	}
	if tarURL != "https://x/pk-2.tar.gz" {
		t.Fatalf("tarURL = %q", tarURL)
	}
	if shaURL != "https://x/pk-2.sha256" {
		t.Fatalf("shaURL = %q", shaURL)
	}
}

// No pack release present is a clear error, not a silent empty result.
func TestLatestPackAsset_NoPackReleaseIsError(t *testing.T) {
	if _, _, _, err := latestPackAsset([]byte(`[{"tag_name":"v1.4.0","assets":[]}]`)); err == nil {
		t.Fatal("expected an error when no pack-* release exists")
	}
}
