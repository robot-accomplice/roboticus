package voice

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

const (
	PlaybackAutoBackend = "auto"
	PlaybackAFPlay      = "afplay"
	PlaybackFFPlay      = "ffplay"
	PlaybackAPLay       = "aplay"
	PlaybackPAPlay      = "paplay"
	PlaybackPowerShell  = "powershell"
)

type PlaybackConfig struct {
	ExecutablePath string
	Backend        string
}

type PlaybackResult struct {
	Backend string        `json:"backend"`
	Player  string        `json:"player"`
	Latency time.Duration `json:"latency,omitempty"`
}

type AudioPlayer struct {
	player playbackCandidate
}

type playbackCandidate struct {
	backend string
	binary  string
	args    func(path string) []string
}

func NewAudioPlayer(cfg PlaybackConfig) (*AudioPlayer, error) {
	candidate, err := resolvePlaybackCandidate(cfg)
	if err != nil {
		return nil, err
	}
	return &AudioPlayer{player: candidate}, nil
}

func (p *AudioPlayer) Play(ctx context.Context, path string) (*PlaybackResult, error) {
	if p == nil {
		return nil, classify(FailureUnavailable, fmt.Errorf("audio player is nil"))
	}
	if strings.TrimSpace(path) == "" {
		return nil, classify(FailureInvalidAudio, fmt.Errorf("audio path is empty"))
	}
	if _, err := os.Stat(path); err != nil {
		return nil, classify(FailureUnavailable, fmt.Errorf("audio file %q unavailable: %w", path, err))
	}
	start := time.Now()
	output, err := exec.CommandContext(ctx, p.player.binary, p.player.args(path)...).CombinedOutput()
	if err != nil {
		return nil, classify(FailureBackendFailed, fmt.Errorf("audio playback failed: %w: %s", err, strings.TrimSpace(string(output))))
	}
	return &PlaybackResult{
		Backend: p.player.backend,
		Player:  p.player.binary,
		Latency: time.Since(start),
	}, nil
}

func resolvePlaybackCandidate(cfg PlaybackConfig) (playbackCandidate, error) {
	if strings.TrimSpace(cfg.ExecutablePath) != "" {
		return playbackCandidate{
			backend: firstNonEmpty(strings.TrimSpace(cfg.Backend), PlaybackAutoBackend),
			binary:  strings.TrimSpace(cfg.ExecutablePath),
			args:    defaultPlaybackArgs(strings.TrimSpace(cfg.Backend)),
		}, nil
	}
	for _, candidate := range playbackCandidates(runtime.GOOS, cfg.Backend) {
		path, err := exec.LookPath(candidate.binary)
		if err == nil {
			candidate.binary = path
			return candidate, nil
		}
	}
	return playbackCandidate{}, classify(FailureUnavailable, fmt.Errorf("no supported audio playback executable found"))
}

func playbackCandidates(goos, backend string) []playbackCandidate {
	requested := strings.ToLower(strings.TrimSpace(backend))
	all := platformPlaybackCandidates(goos)
	if requested == "" || requested == PlaybackAutoBackend {
		return all
	}
	filtered := make([]playbackCandidate, 0, 1)
	for _, candidate := range all {
		if candidate.backend == requested || candidate.binary == requested {
			filtered = append(filtered, candidate)
		}
	}
	return filtered
}

func platformPlaybackCandidates(goos string) []playbackCandidate {
	ffplay := playbackCandidate{backend: PlaybackFFPlay, binary: PlaybackFFPlay, args: ffplayArgs}
	switch goos {
	case "darwin":
		return []playbackCandidate{
			{backend: PlaybackAFPlay, binary: PlaybackAFPlay, args: singlePathArg},
			ffplay,
		}
	case "linux":
		return []playbackCandidate{
			{backend: PlaybackPAPlay, binary: PlaybackPAPlay, args: singlePathArg},
			{backend: PlaybackAPLay, binary: PlaybackAPLay, args: singlePathArg},
			ffplay,
		}
	case "windows":
		return []playbackCandidate{
			{backend: PlaybackPowerShell, binary: "powershell.exe", args: powershellPlaybackArgs},
			{backend: PlaybackPowerShell, binary: "powershell", args: powershellPlaybackArgs},
			ffplay,
		}
	default:
		return []playbackCandidate{ffplay}
	}
}

func defaultPlaybackArgs(backend string) func(string) []string {
	switch strings.ToLower(strings.TrimSpace(backend)) {
	case PlaybackFFPlay:
		return ffplayArgs
	case PlaybackPowerShell:
		return powershellPlaybackArgs
	default:
		return singlePathArg
	}
}

func singlePathArg(path string) []string {
	return []string{path}
}

func ffplayArgs(path string) []string {
	return []string{"-nodisp", "-autoexit", "-loglevel", "error", path}
}

func powershellPlaybackArgs(path string) []string {
	return []string{
		"-NoProfile",
		"-Command",
		fmt.Sprintf(`$p = New-Object System.Media.SoundPlayer %q; $p.PlaySync()`, path),
	}
}
