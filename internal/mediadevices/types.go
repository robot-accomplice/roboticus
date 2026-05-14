package mediadevices

import "context"

const (
	KindAudioInput  = "audio_input"
	KindAudioOutput = "audio_output"
	KindVideoInput  = "video_input"
	KindScreenInput = "screen_input"

	ProviderFFmpegAVFoundation = "ffmpeg_avfoundation"
	ProviderImageSnap          = "imagesnap"
	ProviderMacOSSystemAudio   = "macos_system_audio"

	StateAvailable   = "available"
	StateUnavailable = "unavailable"
)

type Device struct {
	Kind     string `json:"kind"`
	Provider string `json:"provider"`
	ID       string `json:"id"`
	Name     string `json:"name"`
	State    string `json:"state"`
	Selected bool   `json:"selected,omitempty"`
	Note     string `json:"note,omitempty"`
}

type Options struct {
	Provider             string
	FFmpegPath           string
	ImageSnapPath        string
	PreferredAudioInput  string
	PreferredAudioOutput string
	PreferredCamera      string
}

type Inventory struct {
	Devices []Device `json:"devices"`
}

type Discoverer interface {
	ListDevices(ctx context.Context, opts Options) ([]Device, error)
}
