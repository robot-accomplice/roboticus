package voice

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/mediadevices"
)

const (
	whisperNormalizeTempPrefix = "whisper-normalize"
	whisperNormalizedInputName = "input-normalized.wav"
	ffmpegPCM16Codec           = "pcm_s16le"
)

// normalizeWhisperAudio is THE audio-preparation rule for whisper.cpp, and it is one
// implementation on purpose: both transcribers front the same engine, so the exec-per-call
// path (WhisperCPPTranscriber) and the bundled sidecar (WhisperServerTranscriber) must
// answer "what can whisper.cpp be handed?" identically. A second copy is how the sidecar
// came to post the raw ogg/opus container Telegram, Signal and WhatsApp deliver, and to
// accept formats the exec path refuses.
//
// Three outcomes, matching whisper.cpp's own decoding ability:
//   - wav/aiff/pcm (and an unset format, which the callers treat as wav): passed through
//     untouched, because whisper.cpp reads them directly.
//   - ogg/opus/mp3/webm: transcoded to 16 kHz mono PCM16 wav through the single shared
//     ffmpeg resolver (mediadevices.ResolveFFmpeg), so voice.ffmpeg_path is honored and a
//     missing ffmpeg is one actionable error rather than per-caller guesswork.
//   - anything else: FailureUnsupported, refused BEFORE any audio moves. Sending a
//     container with no transcode rule is not a degraded transcription, it is a wrong one.
//
// It returns bytes rather than a path because the two callers need different things (a
// file to hand a subprocess, a multipart body to upload) and bytes are what both start
// from. The returned format is what the returned bytes actually are, so a caller naming
// the payload (a filename, an extension) cannot label transcoded audio with the source
// container's name.
func normalizeWhisperAudio(ctx context.Context, ffmpegPath string, audio []byte, format AudioFormat) ([]byte, AudioFormat, error) {
	switch format {
	case "", AudioWav, AudioAIFF, AudioPCM:
		return audio, format, nil
	case AudioOgg, AudioOpus, AudioMP3, AudioWebM:
		return transcodeWhisperAudio(ctx, ffmpegPath, audio, format)
	default:
		return nil, "", classify(FailureUnsupported, fmt.Errorf("unsupported audio format %q for whisper.cpp transcription", format))
	}
}

// transcodeWhisperAudio runs the ffmpeg conversion in a temp dir it owns and removes,
// so neither caller has to manage scratch space for an intermediate that is never the
// artifact of record.
func transcodeWhisperAudio(ctx context.Context, ffmpegPath string, audio []byte, format AudioFormat) ([]byte, AudioFormat, error) {
	resolved, err := mediadevices.ResolveFFmpeg(ffmpegPath, core.ConfigDir())
	if err != nil {
		return nil, "", classify(FailureUnavailable, fmt.Errorf("ffmpeg is required to normalize %s audio before whisper.cpp transcription: %w", format, err))
	}
	dir, err := core.NewCaptureTempDir(whisperNormalizeTempPrefix)
	if err != nil {
		return nil, "", classify(FailureBackendFailed, fmt.Errorf("create whisper normalization temp dir: %w", err))
	}
	defer func() { _ = os.RemoveAll(dir) }()

	inputPath := filepath.Join(dir, whisperInputPrefix+"."+string(format))
	if err := os.WriteFile(inputPath, audio, 0o600); err != nil {
		return nil, "", classify(FailureInvalidAudio, fmt.Errorf("write whisper audio input: %w", err))
	}
	outputPath := filepath.Join(dir, whisperNormalizedInputName)
	output, err := exec.CommandContext(ctx, resolved, buildFFmpegNormalizeArgs(inputPath, outputPath)...).CombinedOutput()
	if err != nil {
		return nil, "", classify(FailureBackendFailed, fmt.Errorf("ffmpeg audio normalization failed: %w: %s", err, strings.TrimSpace(string(output))))
	}
	normalized, err := os.ReadFile(outputPath)
	if err != nil {
		return nil, "", classify(FailureBackendFailed, fmt.Errorf("ffmpeg audio normalization did not produce %q: %w", outputPath, err))
	}
	if len(normalized) == 0 {
		return nil, "", classify(FailureInvalidAudio, fmt.Errorf("ffmpeg audio normalization produced empty audio"))
	}
	return normalized, AudioWav, nil
}

func buildFFmpegNormalizeArgs(inputPath, outputPath string) []string {
	return []string{
		"-hide_banner",
		"-loglevel", "error",
		"-i", inputPath,
		"-ar", ffmpegAudioSampleRate,
		"-ac", ffmpegAudioChannels,
		"-c:a", ffmpegPCM16Codec,
		"-y", outputPath,
	}
}
