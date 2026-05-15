package mediaegress

import (
	"context"
	"fmt"
	"strings"

	"roboticus/internal/channel"
	"roboticus/internal/core"
	"roboticus/internal/voice"
)

// SpeechResult is the transport-neutral response audio prepared by runtime
// media services after the canonical assistant response exists.
type SpeechResult struct {
	Attachment channel.MediaAttachment
	Backend    string
	Voice      string
}

// PrepareSpeech prepares optional TTS output from central runtime voice config.
// Disabled voice output returns nil so text delivery can continue.
func PrepareSpeech(ctx context.Context, cfg core.Config, sourceChannel, content string) (*SpeechResult, error) {
	if !cfg.Voice.Enabled {
		return nil, nil
	}
	svc, err := voice.NewService(voice.ConfigFromCore(cfg))
	if err != nil {
		return nil, err
	}
	return PrepareSpeechWithService(ctx, svc, sourceChannel, content)
}

func PrepareSpeechWithService(ctx context.Context, svc *voice.Service, sourceChannel, content string) (*SpeechResult, error) {
	spoken := cleanSpeechText(content)
	if strings.TrimSpace(spoken) == "" {
		return nil, nil
	}
	result, err := svc.Synthesize(ctx, voice.SynthesisRequest{
		Text:          spoken,
		Format:        voice.AudioWav,
		Voice:         voice.TTSVoiceNeutral,
		SourceChannel: sourceChannel,
	})
	if err != nil {
		return nil, err
	}
	return &SpeechResult{
		Attachment: channel.MediaAttachment{
			Type:        channel.MediaAudio,
			Filename:    responseAudioFilename(result.Format),
			ContentType: responseAudioContentType(result.Format),
			SizeBytes:   int64(len(result.Audio)),
			Data:        result.Audio,
		},
		Backend: result.Backend,
		Voice:   result.Voice,
	}, nil
}

func cleanSpeechText(content string) string {
	spoken := channel.FormatFor("voice").Format(content)
	spoken = strings.TrimSpace(spoken)
	for _, prefix := range []string{"assistant:", "Assistant:", "roboticus:", "Roboticus:"} {
		if strings.HasPrefix(spoken, prefix) {
			spoken = strings.TrimSpace(strings.TrimPrefix(spoken, prefix))
		}
	}
	if strings.TrimSpace(strings.ReplaceAll(spoken, "(code block)", "")) == "(end of code)" {
		return ""
	}
	return spoken
}

func responseAudioFilename(format voice.AudioFormat) string {
	switch format {
	case voice.AudioAIFF:
		return "assistant-response.aiff"
	case voice.AudioMP3:
		return "assistant-response.mp3"
	case voice.AudioOgg, voice.AudioOpus:
		return "assistant-response.ogg"
	case voice.AudioWebM:
		return "assistant-response.webm"
	default:
		return "assistant-response.wav"
	}
}

func responseAudioContentType(format voice.AudioFormat) string {
	switch format {
	case voice.AudioAIFF:
		return "audio/aiff"
	case voice.AudioMP3:
		return "audio/mpeg"
	case voice.AudioOgg, voice.AudioOpus:
		return "audio/ogg"
	case voice.AudioWebM:
		return "audio/webm"
	case voice.AudioWav:
		return "audio/wav"
	default:
		return fmt.Sprintf("audio/%s", format)
	}
}
