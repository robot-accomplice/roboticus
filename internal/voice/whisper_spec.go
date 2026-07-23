package voice

import "strings"

// WhisperSpec pins a single whisper.cpp ggml model file to an immutable source
// and its content hash. whisper.cpp is a different engine from llama.cpp
// (its own binary, its own model family - ggml, not gguf), so it gets its own
// spec type here rather than reusing llm.GGUFSpec; the shape mirrors
// GGUFSpec's pinning discipline, not its type.
type WhisperSpec struct {
	Repo     string // HuggingFace repo id, e.g. "ggerganov/whisper.cpp"
	Revision string // immutable commit SHA (NOT a branch name)
	File     string // file name within the repo
	SHA256   string // lowercase hex SHA256 of the file content (the Git-LFS oid)
	// URL, when set, is the exact download URL to fetch the bytes from, overriding
	// the HuggingFace-derived resolve URL. It exists for alternative catalog sources
	// whose hosted files are addressed by a self-contained URL rather than a
	// repo/revision/file triple. The SHA256 pin still governs tamper-evidence: the
	// origin of the URL is untrusted, the content hash is the control (identical
	// fail-closed verification as the HF path).
	URL string
	// ModelName is the exact model identifier every transcript names. It is not
	// part of the download pin - it is the forensic label a transcript carries so
	// a later reader can tell which model produced it. A spec without one is not
	// usable even if the bytes are fully pinned.
	ModelName string
}

// IsConfigured reports whether a WhisperSpec has been populated with the
// minimum fields needed to provision it and name its output. A zero/partial
// spec means "no whisper model configured" and is the disabled signal, never
// an error.
//
// Provisioning needs Repo + File + SHA256 always, plus a way to locate the bytes:
// either a HuggingFace Revision (the resolve URL is built from repo/revision/file)
// OR an explicit URL (an alternative source whose hosted file is self-addressed).
// Requiring one of the two keeps HF-pinned specs unchanged while admitting
// URL-sourced specs that legitimately have no HF commit SHA. ModelName is
// required beyond that: it is what every transcript names for forensics, so a
// spec without it is not usable.
func (s WhisperSpec) IsConfigured() bool {
	locatable := strings.TrimSpace(s.Revision) != "" || strings.TrimSpace(s.URL) != ""
	return strings.TrimSpace(s.Repo) != "" &&
		strings.TrimSpace(s.File) != "" &&
		strings.TrimSpace(s.SHA256) != "" &&
		locatable &&
		strings.TrimSpace(s.ModelName) != ""
}
