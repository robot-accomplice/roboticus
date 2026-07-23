package voice

import "testing"

// TestWhisperSpec_IsConfigured mirrors llm.GGUFSpec.IsConfigured's cases (Repo +
// File + SHA256 required, plus either Revision or URL to locate the bytes) and
// adds the ModelName-required case: a spec without a ModelName is not usable
// because ModelName is what every transcript names for forensics.
func TestWhisperSpec_IsConfigured(t *testing.T) {
	tests := []struct {
		name string
		spec WhisperSpec
		want bool
	}{
		{name: "zero value -> disabled, not an error", spec: WhisperSpec{}, want: false},
		{
			name: "fully specified with Revision -> configured",
			spec: WhisperSpec{
				Repo:      "ggerganov/whisper.cpp",
				Revision:  "0123456789abcdef0123456789abcdef01234567",
				File:      "ggml-base.en.bin",
				SHA256:    "deadbeef",
				ModelName: "whisper-base.en",
			},
			want: true,
		},
		{
			name: "fully specified with URL instead of Revision -> configured",
			spec: WhisperSpec{
				Repo:      "ggerganov/whisper.cpp",
				URL:       "https://example.com/ggml-base.en.bin",
				File:      "ggml-base.en.bin",
				SHA256:    "deadbeef",
				ModelName: "whisper-base.en",
			},
			want: true,
		},
		{
			name: "missing Repo -> disabled",
			spec: WhisperSpec{
				Revision:  "0123456789abcdef0123456789abcdef01234567",
				File:      "ggml-base.en.bin",
				SHA256:    "deadbeef",
				ModelName: "whisper-base.en",
			},
			want: false,
		},
		{
			name: "missing File -> disabled",
			spec: WhisperSpec{
				Repo:      "ggerganov/whisper.cpp",
				Revision:  "0123456789abcdef0123456789abcdef01234567",
				SHA256:    "deadbeef",
				ModelName: "whisper-base.en",
			},
			want: false,
		},
		{
			name: "missing SHA256 -> disabled",
			spec: WhisperSpec{
				Repo:      "ggerganov/whisper.cpp",
				Revision:  "0123456789abcdef0123456789abcdef01234567",
				File:      "ggml-base.en.bin",
				ModelName: "whisper-base.en",
			},
			want: false,
		},
		{
			name: "missing both Revision and URL -> disabled (not locatable)",
			spec: WhisperSpec{
				Repo:      "ggerganov/whisper.cpp",
				File:      "ggml-base.en.bin",
				SHA256:    "deadbeef",
				ModelName: "whisper-base.en",
			},
			want: false,
		},
		{
			name: "missing ModelName despite otherwise complete pin -> disabled",
			spec: WhisperSpec{
				Repo:     "ggerganov/whisper.cpp",
				Revision: "0123456789abcdef0123456789abcdef01234567",
				File:     "ggml-base.en.bin",
				SHA256:   "deadbeef",
			},
			want: false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.spec.IsConfigured(); got != tc.want {
				t.Fatalf("IsConfigured() = %v, want %v for spec %+v", got, tc.want, tc.spec)
			}
		})
	}
}
