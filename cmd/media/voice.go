package media

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/channel"
	"roboticus/internal/core"
	"roboticus/internal/daemon"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/mediadevices"
	"roboticus/internal/pipeline"
	"roboticus/internal/voice"
)

const (
	defaultVoiceProofTimeout = 2 * time.Minute
	defaultVoiceOutputFile   = "roboticus-voice-output.wav"
)

var voiceCmd = &cobra.Command{
	Use:   "voice",
	Short: "Exercise runtime-owned speech services",
	Long:  "Exercise Roboticus speech services through the central runtime voice package. These commands do not call the HTTP API or channel connectors.",
}

var voiceTranscribeCmd = &cobra.Command{
	Use:   "transcribe <audio-file>",
	Short: "Transcribe an audio file through the runtime STT service",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}
		vcfg := voiceConfigFromCore(cfg)
		enableForDrill, _ := cmd.Flags().GetBool("enable-for-drill")
		if enableForDrill {
			vcfg.Enabled = true
		}
		vcfg.STTBackend, _ = cmd.Flags().GetString("backend")
		if cmd.Flags().Changed("whisper-bin") {
			vcfg.WhisperPath, _ = cmd.Flags().GetString("whisper-bin")
		}
		if cmd.Flags().Changed("whisper-model") {
			vcfg.WhisperModelPath, _ = cmd.Flags().GetString("whisper-model")
		}
		audioPath := args[0]
		audio, err := os.ReadFile(audioPath)
		if err != nil {
			return fmt.Errorf("read audio file: %w", err)
		}
		svc, err := voice.NewService(vcfg)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), defaultVoiceProofTimeout)
		defer cancel()
		result, err := svc.Transcribe(ctx, voice.TranscriptionRequest{
			Audio:         audio,
			Format:        audioFormatFromPath(audioPath),
			SourceChannel: voice.DefaultSourceChannel,
			Filename:      filepath.Base(audioPath),
		})
		if err != nil {
			return err
		}
		cmdutil.OutputResult(result, func(any) {
			fmt.Printf("Transcript  %s\n", result.Text)
			fmt.Printf("Backend     %s\n", result.Backend)
			fmt.Printf("Model       %s\n", result.Model)
			fmt.Printf("Latency     %s\n", result.Latency.Round(time.Millisecond))
			fmt.Printf("Confidence  %.2f\n", result.Confidence)
		})
		return nil
	},
}

var voiceRecordCmd = &cobra.Command{
	Use:   "record",
	Short: "Record selected microphone audio through the runtime voice service",
	RunE: func(cmd *cobra.Command, _ []string) error {
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}
		vcfg := voiceConfigFromCore(cfg)
		deviceID, _ := cmd.Flags().GetString("input-device")
		if strings.TrimSpace(deviceID) == "" {
			deviceID = vcfg.InputDeviceID
		}
		ffmpegPath, _ := cmd.Flags().GetString("ffmpeg-bin")
		seconds, _ := cmd.Flags().GetFloat64("seconds")
		outputPath, _ := cmd.Flags().GetString("out")
		recorder, err := voice.NewFFmpegAVFoundationRecorder(voice.FFmpegAVFoundationRecorderConfig{ExecutablePath: ffmpegPath})
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), time.Duration((seconds+10)*float64(time.Second)))
		defer cancel()
		result, err := recorder.Record(ctx, voice.RecordingRequest{
			DeviceID: deviceID,
			Duration: time.Duration(seconds * float64(time.Second)),
			Format:   voice.AudioWav,
			Filename: filepath.Base(outputPath),
		})
		if err != nil {
			return err
		}
		if err := os.WriteFile(outputPath, result.Audio, 0o600); err != nil {
			return fmt.Errorf("write recorded audio: %w", err)
		}
		cmdutil.OutputResult(struct {
			Device  string `json:"device"`
			Format  string `json:"format"`
			Latency string `json:"latency"`
			Path    string `json:"path"`
			Bytes   int    `json:"bytes"`
		}{
			Device:  result.DeviceID,
			Format:  string(result.Format),
			Latency: result.Latency.Round(time.Millisecond).String(),
			Path:    outputPath,
			Bytes:   len(result.Audio),
		}, func(any) {
			fmt.Printf("Audio       %s\n", outputPath)
			fmt.Printf("Device      %s\n", result.DeviceID)
			fmt.Printf("Format      %s\n", result.Format)
			fmt.Printf("Latency     %s\n", result.Latency.Round(time.Millisecond))
			fmt.Printf("Bytes       %d\n", len(result.Audio))
		})
		return nil
	},
}

var voiceSynthesizeCmd = &cobra.Command{
	Use:   "synthesize <text>",
	Short: "Synthesize text through the runtime TTS service",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}
		vcfg := voiceConfigFromCore(cfg)
		enableForDrill, _ := cmd.Flags().GetBool("enable-for-drill")
		if enableForDrill {
			vcfg.Enabled = true
		}
		vcfg.TTSBackend, _ = cmd.Flags().GetString("backend")
		if cmd.Flags().Changed("tts-bin") {
			vcfg.TTSPath, _ = cmd.Flags().GetString("tts-bin")
		}
		if cmd.Flags().Changed("tts-model") {
			vcfg.TTSModel, _ = cmd.Flags().GetString("tts-model")
		}
		if cmd.Flags().Changed("voice") {
			vcfg.TTSVoice, _ = cmd.Flags().GetString("voice")
		}
		outputPath, _ := cmd.Flags().GetString("out")
		play, _ := cmd.Flags().GetBool("play")
		playBin, _ := cmd.Flags().GetString("play-bin")
		playBackend, _ := cmd.Flags().GetString("play-backend")
		svc, err := voice.NewService(vcfg)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), defaultVoiceProofTimeout)
		defer cancel()
		result, err := svc.Synthesize(ctx, voice.SynthesisRequest{
			Text:          args[0],
			Format:        audioFormatFromPath(outputPath),
			Voice:         vcfg.TTSVoice,
			SourceChannel: voice.DefaultSourceChannel,
		})
		if err != nil {
			return err
		}
		if err := os.WriteFile(outputPath, result.Audio, 0o600); err != nil {
			return fmt.Errorf("write synthesized audio: %w", err)
		}
		if play {
			player, err := voice.NewAudioPlayer(voice.PlaybackConfig{ExecutablePath: playBin, Backend: playBackend})
			if err != nil {
				return err
			}
			if _, err := player.Play(ctx, outputPath); err != nil {
				return err
			}
		}
		cmdutil.OutputResult(struct {
			Backend string `json:"backend"`
			Model   string `json:"model,omitempty"`
			Voice   string `json:"voice,omitempty"`
			Format  string `json:"format"`
			Latency string `json:"latency"`
			Path    string `json:"path"`
			Bytes   int    `json:"bytes"`
		}{
			Backend: result.Backend,
			Model:   result.Model,
			Voice:   result.Voice,
			Format:  string(result.Format),
			Latency: result.Latency.Round(time.Millisecond).String(),
			Path:    outputPath,
			Bytes:   len(result.Audio),
		}, func(any) {
			fmt.Printf("Audio       %s\n", outputPath)
			fmt.Printf("Backend     %s\n", result.Backend)
			fmt.Printf("Model       %s\n", result.Model)
			fmt.Printf("Latency     %s\n", result.Latency.Round(time.Millisecond))
			fmt.Printf("Bytes       %d\n", len(result.Audio))
		})
		return nil
	},
}

var voiceConverseCmd = &cobra.Command{
	Use:   "converse [audio-file]",
	Short: "Transcribe audio, run the normal pipeline, and synthesize the response",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}
		vcfg := voiceConfigFromCore(cfg)
		enableForDrill, _ := cmd.Flags().GetBool("enable-for-drill")
		if enableForDrill {
			vcfg.Enabled = true
		}
		vcfg.STTBackend, _ = cmd.Flags().GetString("stt-backend")
		vcfg.TTSBackend, _ = cmd.Flags().GetString("tts-backend")
		if cmd.Flags().Changed("input-device") {
			vcfg.InputDeviceID, _ = cmd.Flags().GetString("input-device")
		}
		if cmd.Flags().Changed("whisper-bin") {
			vcfg.WhisperPath, _ = cmd.Flags().GetString("whisper-bin")
		}
		if cmd.Flags().Changed("whisper-model") {
			vcfg.WhisperModelPath, _ = cmd.Flags().GetString("whisper-model")
		}
		if cmd.Flags().Changed("tts-bin") {
			vcfg.TTSPath, _ = cmd.Flags().GetString("tts-bin")
		}
		if cmd.Flags().Changed("tts-model") {
			vcfg.TTSModel, _ = cmd.Flags().GetString("tts-model")
		}
		if cmd.Flags().Changed("voice") {
			vcfg.TTSVoice, _ = cmd.Flags().GetString("voice")
		}
		outputPath, _ := cmd.Flags().GetString("out")
		play, _ := cmd.Flags().GetBool("play")
		playBin, _ := cmd.Flags().GetString("play-bin")
		playBackend, _ := cmd.Flags().GetString("play-backend")
		modelOverride, _ := cmd.Flags().GetString("model")
		audioPath, audio, format, err := voiceAudioForConverse(cmd, args, vcfg)
		if err != nil {
			return err
		}
		svc, err := voice.NewService(vcfg)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), 10*defaultVoiceProofTimeout)
		defer cancel()
		transcript, err := svc.Transcribe(ctx, voice.TranscriptionRequest{
			Audio:         audio,
			Format:        format,
			SourceChannel: voice.DefaultSourceChannel,
			Filename:      filepath.Base(audioPath),
		})
		if err != nil {
			return err
		}
		if cfg.Database.Path != ":memory:" {
			if err := cmdutil.EnsureParentDir(cfg.Database.Path); err != nil {
				return fmt.Errorf("prepare runtime database path: %w", err)
			}
		}
		store, err := db.Open(cfg.Database.Path)
		if err != nil {
			return fmt.Errorf("open runtime database: %w", err)
		}
		defer func() { _ = store.Close() }()
		runtime, err := daemon.NewLocalPipelineRuntime(ctx, &cfg, store)
		if err != nil {
			return err
		}
		defer runtime.Close()
		agentName := cfg.Agent.Name
		if strings.TrimSpace(agentName) == "" {
			agentName = "Roboticus"
		}
		audioPart := voice.AudioContentPart(voice.TranscriptionRequest{
			Audio:         audio,
			Format:        format,
			SourceChannel: voice.DefaultSourceChannel,
			Filename:      filepath.Base(audioPath),
		}, transcript)
		outcome, err := pipeline.RunPipeline(ctx, runtime.Pipeline, pipeline.PresetVoice(), pipeline.Input{
			Content:       transcript.Text,
			ContentParts:  []llm.ContentPart{audioPart},
			AgentName:     agentName,
			Platform:      "voice",
			SenderID:      "local-cli",
			ChatID:        "local-cli",
			ModelOverride: modelOverride,
			NoCache:       true,
		})
		if err != nil {
			return err
		}
		spokenResponse := channel.FormatFor(voice.DefaultSourceChannel).Format(outcome.Content)
		speech, err := svc.Synthesize(ctx, voice.SynthesisRequest{
			Text:          spokenResponse,
			Format:        audioFormatFromPath(outputPath),
			Voice:         vcfg.TTSVoice,
			SourceChannel: voice.DefaultSourceChannel,
		})
		if err != nil {
			return err
		}
		if err := os.WriteFile(outputPath, speech.Audio, 0o600); err != nil {
			return fmt.Errorf("write synthesized response audio: %w", err)
		}
		if play {
			player, err := voice.NewAudioPlayer(voice.PlaybackConfig{ExecutablePath: playBin, Backend: playBackend})
			if err != nil {
				return err
			}
			if _, err := player.Play(ctx, outputPath); err != nil {
				return err
			}
		}
		cmdutil.OutputResult(struct {
			Transcript        string `json:"transcript"`
			Response          string `json:"response"`
			RawResponse       string `json:"raw_response,omitempty"`
			Model             string `json:"model,omitempty"`
			TranscribeBackend string `json:"transcribe_backend"`
			SynthesizeBackend string `json:"synthesize_backend"`
			TranscribeLatency string `json:"transcribe_latency"`
			SynthesizeLatency string `json:"synthesize_latency"`
			AudioPath         string `json:"audio_path"`
			InputDeviceID     string `json:"input_device_id,omitempty"`
			OutputDeviceID    string `json:"output_device_id,omitempty"`
			AudioBytes        int    `json:"audio_bytes"`
		}{
			Transcript:        transcript.Text,
			Response:          spokenResponse,
			RawResponse:       outcome.Content,
			Model:             outcome.Model,
			TranscribeBackend: transcript.Backend,
			SynthesizeBackend: speech.Backend,
			TranscribeLatency: transcript.Latency.Round(time.Millisecond).String(),
			SynthesizeLatency: speech.Latency.Round(time.Millisecond).String(),
			AudioPath:         outputPath,
			InputDeviceID:     vcfg.InputDeviceID,
			OutputDeviceID:    vcfg.OutputDeviceID,
			AudioBytes:        len(speech.Audio),
		}, func(any) {
			fmt.Printf("Transcript  %s\n", transcript.Text)
			fmt.Printf("Response    %s\n", spokenResponse)
			fmt.Printf("Model       %s\n", outcome.Model)
			fmt.Printf("STT         %s (%s)\n", transcript.Backend, transcript.Latency.Round(time.Millisecond))
			fmt.Printf("TTS         %s (%s)\n", speech.Backend, speech.Latency.Round(time.Millisecond))
			if vcfg.InputDeviceID != "" {
				fmt.Printf("InputDevice %s\n", vcfg.InputDeviceID)
			}
			if vcfg.OutputDeviceID != "" {
				fmt.Printf("OutputPref  %s\n", vcfg.OutputDeviceID)
			}
			fmt.Printf("Audio       %s (%d bytes)\n", outputPath, len(speech.Audio))
		})
		return nil
	},
}

var voiceDevicesCmd = &cobra.Command{
	Use:   "devices",
	Short: "List microphones and audio output routes",
	RunE: func(cmd *cobra.Command, _ []string) error {
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}
		ffmpegPath, _ := cmd.Flags().GetString("ffmpeg-bin")
		opts := mediadevices.Options{
			FFmpegPath:           ffmpegPath,
			PreferredAudioInput:  cfg.Voice.InputDeviceID,
			PreferredAudioOutput: cfg.Voice.OutputDeviceID,
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), defaultVoiceProofTimeout)
		defer cancel()
		inventory, err := mediadevices.DefaultService(opts).List(ctx, opts)
		if err != nil {
			return err
		}
		inventory.Devices = mediadevices.FilterByKind(inventory.Devices, mediadevices.KindAudioInput, mediadevices.KindAudioOutput)
		cmdutil.OutputResult(inventory, func(any) {
			printMediaDevices(inventory.Devices)
		})
		return nil
	},
}

func init() {
	voiceTranscribeCmd.Flags().Bool("enable-for-drill", false, "temporarily enable voice for this manual proof command")
	voiceTranscribeCmd.Flags().String("backend", voice.BackendWhisperCPP, "STT backend")
	voiceTranscribeCmd.Flags().String("whisper-bin", "", "whisper.cpp executable path")
	voiceTranscribeCmd.Flags().String("whisper-model", "", "whisper.cpp model path")

	voiceSynthesizeCmd.Flags().Bool("enable-for-drill", false, "temporarily enable voice for this manual proof command")
	voiceSynthesizeCmd.Flags().String("backend", voice.BackendPiper, "TTS backend")
	voiceSynthesizeCmd.Flags().String("tts-bin", "", "TTS executable path")
	voiceSynthesizeCmd.Flags().String("tts-model", "", "TTS model path")
	voiceSynthesizeCmd.Flags().String("voice", "", "TTS voice")
	voiceSynthesizeCmd.Flags().String("out", defaultVoiceOutputFile, "audio output path")
	voiceSynthesizeCmd.Flags().Bool("play", false, "play synthesized audio locally after writing it")
	voiceSynthesizeCmd.Flags().String("play-bin", "", "audio playback executable path")
	voiceSynthesizeCmd.Flags().String("play-backend", voice.PlaybackAutoBackend, "audio playback backend")

	voiceRecordCmd.Flags().String("input-device", "", "microphone device identifier; for ffmpeg AVFoundation use values like none:3")
	voiceRecordCmd.Flags().String("ffmpeg-bin", "", "ffmpeg executable path")
	voiceRecordCmd.Flags().Float64("seconds", 6, "recording duration in seconds")
	voiceRecordCmd.Flags().String("out", "roboticus-voice-input.wav", "recorded audio output path")

	voiceConverseCmd.Flags().Bool("enable-for-drill", false, "temporarily enable voice for this manual proof command")
	voiceConverseCmd.Flags().String("stt-backend", voice.BackendWhisperCPP, "STT backend")
	voiceConverseCmd.Flags().String("tts-backend", voice.BackendPiper, "TTS backend")
	voiceConverseCmd.Flags().String("whisper-bin", "", "whisper.cpp executable path")
	voiceConverseCmd.Flags().String("whisper-model", "", "whisper.cpp model path")
	voiceConverseCmd.Flags().String("tts-bin", "", "TTS executable path")
	voiceConverseCmd.Flags().String("tts-model", "", "TTS model path")
	voiceConverseCmd.Flags().String("voice", "", "TTS voice")
	voiceConverseCmd.Flags().String("out", defaultVoiceOutputFile, "audio output path")
	voiceConverseCmd.Flags().Bool("play", false, "play synthesized response audio locally after writing it")
	voiceConverseCmd.Flags().String("play-bin", "", "audio playback executable path")
	voiceConverseCmd.Flags().String("play-backend", voice.PlaybackAutoBackend, "audio playback backend")
	voiceConverseCmd.Flags().String("model", "", "model override for the agent response")
	voiceConverseCmd.Flags().String("input-device", "", "microphone device identifier used when no audio file is supplied")
	voiceConverseCmd.Flags().String("ffmpeg-bin", "", "ffmpeg executable path for microphone capture")
	voiceConverseCmd.Flags().Float64("record-seconds", 6, "recording duration when no audio file is supplied")

	voiceDevicesCmd.Flags().String("ffmpeg-bin", "", "ffmpeg executable path for AVFoundation audio input discovery")

	voiceCmd.AddCommand(voiceDevicesCmd, voiceRecordCmd, voiceTranscribeCmd, voiceSynthesizeCmd, voiceConverseCmd)
}

func voiceAudioForConverse(cmd *cobra.Command, args []string, vcfg voice.Config) (string, []byte, voice.AudioFormat, error) {
	if len(args) == 1 {
		audioPath := args[0]
		audio, err := os.ReadFile(audioPath)
		if err != nil {
			return "", nil, "", fmt.Errorf("read audio file: %w", err)
		}
		return audioPath, audio, audioFormatFromPath(audioPath), nil
	}
	deviceID, _ := cmd.Flags().GetString("input-device")
	if strings.TrimSpace(deviceID) == "" {
		deviceID = vcfg.InputDeviceID
	}
	ffmpegPath, _ := cmd.Flags().GetString("ffmpeg-bin")
	seconds, _ := cmd.Flags().GetFloat64("record-seconds")
	recorder, err := voice.NewFFmpegAVFoundationRecorder(voice.FFmpegAVFoundationRecorderConfig{ExecutablePath: ffmpegPath})
	if err != nil {
		return "", nil, "", err
	}
	ctx, cancel := context.WithTimeout(cmd.Context(), time.Duration((seconds+10)*float64(time.Second)))
	defer cancel()
	result, err := recorder.Record(ctx, voice.RecordingRequest{
		DeviceID: deviceID,
		Duration: time.Duration(seconds * float64(time.Second)),
		Format:   voice.AudioWav,
		Filename: "roboticus-voice-input.wav",
	})
	if err != nil {
		return "", nil, "", err
	}
	return result.Filename, result.Audio, result.Format, nil
}

func voiceConfigFromCore(cfg core.Config) voice.Config {
	return voice.Config{
		Enabled:          cfg.Voice.Enabled,
		STTBackend:       cfg.Voice.STTBackend,
		TTSBackend:       cfg.Voice.TTSBackend,
		STTModel:         cfg.Voice.STTModel,
		TTSModel:         cfg.Voice.TTSModel,
		TTSVoice:         cfg.Voice.TTSVoice,
		TTSPath:          cfg.Voice.TTSPath,
		WhisperPath:      cfg.Voice.WhisperPath,
		WhisperModelPath: cfg.Voice.WhisperModelPath,
		InputDeviceID:    cfg.Voice.InputDeviceID,
		OutputDeviceID:   cfg.Voice.OutputDeviceID,
		SampleRate:       cfg.Voice.SampleRate,
		MinConfidence:    cfg.Voice.MinConfidence,
		APIKey:           "",
		APIBaseURL:       cfg.Voice.APIBaseURL,
	}
}

func audioFormatFromPath(path string) voice.AudioFormat {
	switch strings.ToLower(strings.TrimPrefix(filepath.Ext(path), ".")) {
	case string(voice.AudioMP3):
		return voice.AudioMP3
	case string(voice.AudioOgg):
		return voice.AudioOgg
	case string(voice.AudioOpus):
		return voice.AudioOpus
	case string(voice.AudioPCM):
		return voice.AudioPCM
	case string(voice.AudioAIFF), "aif":
		return voice.AudioAIFF
	default:
		return voice.AudioWav
	}
}
