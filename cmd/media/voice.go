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

	voiceCmd.AddCommand(voiceTranscribeCmd, voiceSynthesizeCmd)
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
