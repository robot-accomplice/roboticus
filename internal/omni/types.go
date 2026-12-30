package omni

// InitRequest configures a llama-omni-server session via POST /v1/stream/omni_init.
type InitRequest struct {
	MediaType        int    `json:"media_type"`
	UseTTS           bool   `json:"use_tts"`
	DuplexMode       bool   `json:"duplex_mode"`
	FCMode           bool   `json:"fc_mode"`
	FCConstrained    bool   `json:"fc_constrained"`
	FCGreedy         bool   `json:"fc_greedy"`
	TTSGPULayers     int    `json:"tts_gpu_layers,omitempty"`
	Token2WavDevice  string `json:"token2wav_device,omitempty"`
	VisionBackend    string `json:"vision_backend,omitempty"`
	OutputDir        string `json:"output_dir,omitempty"`
	AssistantPrompt  string `json:"assistant_prompt,omitempty"`
	VoiceClonePrompt string `json:"voice_clone_prompt,omitempty"`
}

// PrefillRequest feeds audio/image/text into an initialized omni session via POST /v1/stream/prefill.
type PrefillRequest struct {
	AudioPathPrefix string `json:"audio_path_prefix"`
	ImgPathPrefix   string `json:"img_path_prefix,omitempty"`
	Text            string `json:"text,omitempty"`
	Cnt             int    `json:"cnt"`
	MaxSliceNums    int    `json:"max_slice_nums,omitempty"`
}

// DecodeRequest triggers SSE token+speech decoding via POST /v1/stream/decode.
type DecodeRequest struct {
	DebugDir      string  `json:"debug_dir,omitempty"`
	Stream        bool    `json:"stream"`
	RoundIdx      int     `json:"round_idx"`
	LengthPenalty float64 `json:"length_penalty,omitempty"`
}

// DecodeEvent is one SSE JSON frame emitted by POST /v1/stream/decode.
type DecodeEvent struct {
	Content   string `json:"content"`
	Stop      bool   `json:"stop"`
	IsListen  bool   `json:"is_listen"`
	EndOfTurn bool   `json:"end_of_turn"`
}

// TurnResult summarizes one completed omni prefill+decode round.
type TurnResult struct {
	Text       string
	IsListen   bool
	AudioFiles []string
	DurationMs int64
}
