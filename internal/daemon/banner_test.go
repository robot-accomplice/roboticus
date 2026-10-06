package daemon

import (
	"strings"
	"testing"
)

// The banner's title treatment is applied by matching bannerTitle against the
// embedded art. Nothing fails when they disagree -- the wordmark simply renders
// as an ordinary line and the typewriter effect disappears, which is invisible
// unless someone is watching a boot. Renaming the product is exactly when they
// drift, so the agreement is asserted rather than assumed.
func TestBannerArtContainsTheTitleTheRendererMatchesOn(t *testing.T) {
	if !strings.Contains(robotBanner, bannerTitle) {
		t.Fatalf("banner.txt does not contain bannerTitle %q, so printBanner would silently skip the title treatment", bannerTitle)
	}
}

// The version line is matched the same way, and fails the same silent way.
func TestBannerArtContainsTheVersionLineTheRendererMatchesOn(t *testing.T) {
	const versionLine = "Autonomous Agent Runtime"
	if !strings.Contains(robotBanner, versionLine) {
		t.Fatalf("banner.txt does not contain %q, so printBanner would never append the version", versionLine)
	}
}
