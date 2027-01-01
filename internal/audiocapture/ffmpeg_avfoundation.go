package audiocapture

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"

	"roboticus/internal/mediadevices"
)

const (
	// ffmpegAVFoundationFormat is the ffmpeg input format for macOS capture.
	ffmpegAVFoundationFormat = "avfoundation"
	// ffmpegDefaultAudioDevice is the avfoundation "default audio, no video"
	// device string used when a request selects no device. This default is
	// avfoundation-specific, so it lives in the ffmpeg provider rather than in
	// the provider-agnostic Service.
	ffmpegDefaultAudioDevice = "none:0"
	// ffmpegPCMFormat streams raw little-endian signed 16-bit PCM.
	ffmpegPCMFormat = "s16le"
	// ffmpegStdoutTarget writes the PCM stream to stdout for the reader.
	ffmpegStdoutTarget = "pipe:1"
	// ffmpegFrameBytes is the read-buffer size for one PCM frame pulled from
	// ffmpeg stdout.
	ffmpegFrameBytes = 4096
)

// FFmpegAVFoundationProvider streams microphone PCM by spawning ffmpeg reading
// the macOS avfoundation input and piping raw PCM to stdout. It is one Provider
// implementation; a native or minimal-build backend is a real second.
type FFmpegAVFoundationProvider struct {
	// ExecutablePath optionally pins the ffmpeg binary; empty resolves ffmpeg
	// on PATH through the shared resolver.
	ExecutablePath string
}

var _ Provider = (*FFmpegAVFoundationProvider)(nil)

// Stream resolves ffmpeg (failing loud with the actionable resolver error when
// absent), spawns the avfoundation capture, and returns a channel of PCM
// frames. The channel closes when ffmpeg stops or the context is cancelled.
func (p *FFmpegAVFoundationProvider) Stream(ctx context.Context, opts StreamOptions) (<-chan Frame, error) {
	if p == nil {
		return nil, classify(FailureUnavailable, fmt.Errorf("ffmpeg avfoundation provider is nil"))
	}
	exe, err := mediadevices.ResolveFFmpeg(p.ExecutablePath)
	if err != nil {
		return nil, classify(FailureUnavailable, err)
	}
	device := firstNonEmpty(opts.DeviceID, ffmpegDefaultAudioDevice)
	sampleRate := firstNonZero(opts.SampleRateHz, DefaultSampleRateHz)
	channels := firstNonZero(opts.Channels, DefaultChannels)

	cmd := exec.CommandContext(ctx, exe, buildFFmpegAVFoundationStreamArgs(device, sampleRate, channels)...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, classify(FailureBackendFailed, fmt.Errorf("open ffmpeg stdout: %w", err))
	}
	if err := cmd.Start(); err != nil {
		return nil, classify(FailureBackendFailed, fmt.Errorf("start ffmpeg avfoundation capture: %w", err))
	}

	// Unbuffered: a blocking send is intentional backpressure so a slow
	// consumer slows ffmpeg instead of frames being dropped or buffered unbounded.
	frames := make(chan Frame)
	go func() {
		defer close(frames)
		defer func() { _ = cmd.Wait() }()
		buf := make([]byte, ffmpegFrameBytes)
		for {
			// Read full fixed-size frames (4096 bytes = 128ms at 16kHz mono) so
			// small OS pipe chunks do not trigger premature VAD hangover cutoffs
			// or fail MinZeroCrossings on tiny partial reads.
			n, readErr := io.ReadFull(stdout, buf)
			if n > 0 {
				chunk := make([]byte, n)
				copy(chunk, buf[:n])
				select {
				case frames <- Frame{PCM: chunk}:
				case <-ctx.Done():
					return
				}
			}
			if readErr != nil {
				if errors.Is(readErr, io.EOF) || errors.Is(readErr, io.ErrUnexpectedEOF) {
					return
				}
				return
			}
		}
	}()
	return frames, nil
}

// buildFFmpegAVFoundationStreamArgs builds the ffmpeg argv for a continuous
// avfoundation capture piped as raw PCM to stdout. It reuses the same proven
// avfoundation input-selection flags as internal/voice's recorder (format,
// device, sample rate, channels) but streams to stdout with no fixed duration
// instead of writing a bounded WAV file.
func buildFFmpegAVFoundationStreamArgs(device string, sampleRateHz, channels int) []string {
	return []string{
		"-hide_banner",
		"-loglevel", "error",
		"-f", ffmpegAVFoundationFormat,
		"-i", device,
		"-ar", strconv.Itoa(sampleRateHz),
		"-ac", strconv.Itoa(channels),
		"-f", ffmpegPCMFormat,
		ffmpegStdoutTarget,
	}
}
