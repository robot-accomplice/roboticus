// Code organization: part of package media, split from voice.go (~500-line cap).
package media

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/channel"
	"roboticus/internal/daemon"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline"
	"roboticus/internal/voice"

	"github.com/spf13/cobra"
)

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
		clearInheritedPiperDefaultVoice(&vcfg, cmd.Flags().Changed("voice"))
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
			printMediaField("Transcript", transcript.Text)
			printMediaField("Response", spokenResponse)
			printMediaField("Model", outcome.Model)
			printMediaField("STT", fmt.Sprintf("%s (%s)", transcript.Backend, transcript.Latency.Round(time.Millisecond)))
			printMediaField("TTS", fmt.Sprintf("%s (%s)", speech.Backend, speech.Latency.Round(time.Millisecond)))
			if vcfg.InputDeviceID != "" {
				printMediaField("InputDevice", vcfg.InputDeviceID)
			}
			if vcfg.OutputDeviceID != "" {
				printMediaField("OutputPref", vcfg.OutputDeviceID)
			}
			printMediaField("Audio", fmt.Sprintf("%s (%d bytes)", outputPath, len(speech.Audio)))
		})
		return nil
	},
}
