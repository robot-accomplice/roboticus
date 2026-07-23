package core

import "strings"

// WhisperSpec pins a single whisper.cpp ggml model file to an immutable source
// and its content hash. whisper.cpp is a different engine from llama.cpp
// (its own binary, its own model family - ggml, not gguf), so it gets its own
// spec type here rather than reusing llm.GGUFSpec; the shape mirrors
// GGUFSpec's pinning discipline, not its type.
//
// It lives in core rather than in internal/voice because core's config
// validator has to answer "is this sidecar usably pinned?" and core cannot
// import voice (voice imports core). internal/voice keeps the type addressable
// as voice.WhisperSpec through a type alias, so there is exactly one type and
// exactly one predicate, not a mirrored pair that can drift.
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

// missingConfigFields is the ONE enumeration of what a whisper spec needs to be
// usable, expressed as the [voice] config keys an operator sets. Both readings of
// that requirement derive from this list: IsConfigured is "the list is empty", and
// the config validator's "set ..." remediation is the list itself. A requirement
// added here therefore shows up in the predicate and in the operator-facing message
// at the same time - there is no second copy to forget.
//
// Naming config keys inside the spec type is deliberate: WhisperSidecarSpec below is
// the only place a WhisperSpec is built from configuration, so these keys are the
// only way an operator can supply the fields.
func (s WhisperSpec) missingConfigFields() []string {
	var missing []string
	if strings.TrimSpace(s.Repo) == "" {
		missing = append(missing, "voice.whisper_sidecar_repo")
	}
	if strings.TrimSpace(s.File) == "" {
		missing = append(missing, "voice.whisper_sidecar_file")
	}
	if strings.TrimSpace(s.SHA256) == "" {
		missing = append(missing, "voice.whisper_sidecar_sha256")
	}
	if strings.TrimSpace(s.Revision) == "" && strings.TrimSpace(s.URL) == "" {
		missing = append(missing, "voice.whisper_sidecar_revision (or voice.whisper_sidecar_url)")
	}
	if strings.TrimSpace(s.ModelName) == "" {
		missing = append(missing, "voice.whisper_sidecar_model_name")
	}
	return missing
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
	return len(s.missingConfigFields()) == 0
}

// WhisperSidecarSpec is the [voice] whisper_sidecar_* fields read as the pinned spec
// the sidecar provisions from. It is the single conversion from configuration to
// spec, so callers never re-assemble the field list themselves.
func (v VoiceRuntimeConfig) WhisperSidecarSpec() WhisperSpec {
	return WhisperSpec{
		Repo:      v.WhisperSidecarRepo,
		Revision:  v.WhisperSidecarRevision,
		File:      v.WhisperSidecarFile,
		SHA256:    v.WhisperSidecarSHA256,
		URL:       v.WhisperSidecarURL,
		ModelName: v.WhisperSidecarModelName,
	}
}
