package media

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"roboticus/cmd/internal/cmdutil"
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
	defaultVoiceOutputFile   = "roboticus-voice-output.aiff"
	afplayBinary             = "afplay"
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
		if cmd.Flags().Changed("voice") {
			vcfg.TTSVoice, _ = cmd.Flags().GetString("voice")
		}
		outputPath, _ := cmd.Flags().GetString("out")
		play, _ := cmd.Flags().GetBool("play")
		svc, err := voice.NewService(vcfg)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), defaultVoiceProofTimeout)
		defer cancel()
		result, err := svc.Synthesize(ctx, voice.SynthesisRequest{
			Text:          args[0],
			Format:        voice.AudioAIFF,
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
			if err := exec.CommandContext(ctx, afplayBinary, outputPath).Run(); err != nil {
				return fmt.Errorf("play synthesized audio: %w", err)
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
	Use:   "converse <audio-file>",
	Short: "Transcribe audio, run the normal pipeline, and synthesize the response",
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
		vcfg.STTBackend, _ = cmd.Flags().GetString("stt-backend")
		vcfg.TTSBackend, _ = cmd.Flags().GetString("tts-backend")
		if cmd.Flags().Changed("whisper-bin") {
			vcfg.WhisperPath, _ = cmd.Flags().GetString("whisper-bin")
		}
		if cmd.Flags().Changed("whisper-model") {
			vcfg.WhisperModelPath, _ = cmd.Flags().GetString("whisper-model")
		}
		if cmd.Flags().Changed("voice") {
			vcfg.TTSVoice, _ = cmd.Flags().GetString("voice")
		}
		outputPath, _ := cmd.Flags().GetString("out")
		play, _ := cmd.Flags().GetBool("play")
		modelOverride, _ := cmd.Flags().GetString("model")
		audioPath := args[0]
		audio, err := os.ReadFile(audioPath)
		if err != nil {
			return fmt.Errorf("read audio file: %w", err)
		}
		svc, err := voice.NewService(vcfg)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), 10*defaultVoiceProofTimeout)
		defer cancel()
		transcript, err := svc.Transcribe(ctx, voice.TranscriptionRequest{
			Audio:         audio,
			Format:        audioFormatFromPath(audioPath),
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
			Format:        audioFormatFromPath(audioPath),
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
		speech, err := svc.Synthesize(ctx, voice.SynthesisRequest{
			Text:          outcome.Content,
			Format:        voice.AudioAIFF,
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
			if err := exec.CommandContext(ctx, afplayBinary, outputPath).Run(); err != nil {
				return fmt.Errorf("play synthesized response audio: %w", err)
			}
		}
		cmdutil.OutputResult(struct {
			Transcript        string `json:"transcript"`
			Response          string `json:"response"`
			Model             string `json:"model,omitempty"`
			TranscribeBackend string `json:"transcribe_backend"`
			SynthesizeBackend string `json:"synthesize_backend"`
			TranscribeLatency string `json:"transcribe_latency"`
			SynthesizeLatency string `json:"synthesize_latency"`
			AudioPath         string `json:"audio_path"`
			AudioBytes        int    `json:"audio_bytes"`
		}{
			Transcript:        transcript.Text,
			Response:          outcome.Content,
			Model:             outcome.Model,
			TranscribeBackend: transcript.Backend,
			SynthesizeBackend: speech.Backend,
			TranscribeLatency: transcript.Latency.Round(time.Millisecond).String(),
			SynthesizeLatency: speech.Latency.Round(time.Millisecond).String(),
			AudioPath:         outputPath,
			AudioBytes:        len(speech.Audio),
		}, func(any) {
			fmt.Printf("Transcript  %s\n", transcript.Text)
			fmt.Printf("Response    %s\n", outcome.Content)
			fmt.Printf("Model       %s\n", outcome.Model)
			fmt.Printf("STT         %s (%s)\n", transcript.Backend, transcript.Latency.Round(time.Millisecond))
			fmt.Printf("TTS         %s (%s)\n", speech.Backend, speech.Latency.Round(time.Millisecond))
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
	voiceSynthesizeCmd.Flags().String("backend", voice.BackendMacOSSay, "TTS backend")
	voiceSynthesizeCmd.Flags().String("voice", "", "TTS voice")
	voiceSynthesizeCmd.Flags().String("out", defaultVoiceOutputFile, "audio output path")
	voiceSynthesizeCmd.Flags().Bool("play", false, "play synthesized audio locally after writing it")

	voiceConverseCmd.Flags().Bool("enable-for-drill", false, "temporarily enable voice for this manual proof command")
	voiceConverseCmd.Flags().String("stt-backend", voice.BackendWhisperCPP, "STT backend")
	voiceConverseCmd.Flags().String("tts-backend", voice.BackendMacOSSay, "TTS backend")
	voiceConverseCmd.Flags().String("whisper-bin", "", "whisper.cpp executable path")
	voiceConverseCmd.Flags().String("whisper-model", "", "whisper.cpp model path")
	voiceConverseCmd.Flags().String("voice", "", "TTS voice")
	voiceConverseCmd.Flags().String("out", defaultVoiceOutputFile, "audio output path")
	voiceConverseCmd.Flags().Bool("play", false, "play synthesized response audio locally after writing it")
	voiceConverseCmd.Flags().String("model", "", "model override for the agent response")

	voiceDevicesCmd.Flags().String("ffmpeg-bin", "", "ffmpeg executable path for AVFoundation audio input discovery")

	voiceCmd.AddCommand(voiceDevicesCmd, voiceTranscribeCmd, voiceSynthesizeCmd, voiceConverseCmd)
}

func voiceConfigFromCore(cfg core.Config) voice.Config {
	return voice.Config{
		Enabled:          cfg.Voice.Enabled,
		STTBackend:       cfg.Voice.STTBackend,
		TTSBackend:       cfg.Voice.TTSBackend,
		STTModel:         cfg.Voice.STTModel,
		TTSModel:         cfg.Voice.TTSModel,
		TTSVoice:         cfg.Voice.TTSVoice,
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
