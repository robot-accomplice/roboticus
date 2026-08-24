package productknowledge

import (
	"embed"
	"io/fs"
)

// embeddedTree is the committed mirror of the product-knowledge pack (manifest + every doc
// source it references), staged by scripts/gen-embedded-pack.sh and compiled into the binary.
// It is the OFFLINE FLOOR: a fresh, air-gapped install with no fetched pack still has complete
// self-knowledge with zero network (KOP-92 (#325) offline-first). The mirror is a generated artifact;
// TestEmbeddedPackMatchesManifest asserts it matches the manifest so it cannot go stale.
//
//go:embed embedded
var embeddedTree embed.FS

// EmbeddedPackFS returns an fs.FS rooted so that ManifestRelativePath and every source.Path
// resolve exactly as they do against a repo/install root on disk (paths are repo-relative).
func EmbeddedPackFS() fs.FS {
	sub, err := fs.Sub(embeddedTree, "embedded")
	if err != nil {
		// Unreachable: "embedded" is a compile-time embed directory. Fail loud if it ever changes.
		panic("productknowledge: embedded pack subtree missing: " + err.Error())
	}
	return sub
}
