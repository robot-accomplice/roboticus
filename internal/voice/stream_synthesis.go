package voice

import (
	"context"
	"fmt"
	"strings"

	"kopos/internal/core"
	"kopos/internal/textutil"
)

// SplitStreamSentences splits text into speakable sentence chunks, coalescing
// very short fragments (< minChars runes) with the following sentence so TTS
// starts quickly without sounding choppy.
func SplitStreamSentences(text string, minChars int) []string {
	if minChars <= 0 {
		minChars = core.DefaultVoiceStreamMinChars
	}
	raw := textutil.Sentences(text)
	if len(raw) == 0 {
		return nil
	}
	var chunks []string
	var cur strings.Builder
	for _, s := range raw {
		if cur.Len() > 0 {
			cur.WriteByte(' ')
		}
		cur.WriteString(s)
		if len([]rune(cur.String())) >= minChars {
			chunks = append(chunks, cur.String())
			cur.Reset()
		}
	}
	if cur.Len() > 0 {
		if len(chunks) > 0 && len([]rune(cur.String())) < minChars/2 {
			chunks[len(chunks)-1] = chunks[len(chunks)-1] + " " + cur.String()
		} else {
			chunks = append(chunks, cur.String())
		}
	}
	return chunks
}

type prefetchedChunk struct {
	sentence string
	res      *SynthesisResult
	err      error
}

// SynthesizeStream synthesizes text sentence-by-sentence with 1-ahead prefetch:
// sentence i+1 is synthesized concurrently while onChunk plays sentence i.
// Cancelling ctx (for example on barge-in) immediately stops both synthesis and playback.
func (s *Service) SynthesizeStream(
	ctx context.Context,
	text string,
	req SynthesisRequest,
	minChars int,
	onChunk func(index int, sentence string, res *SynthesisResult) error,
) error {
	if s == nil {
		return classify(FailureUnavailable, fmt.Errorf("voice service is nil"))
	}
	if !s.cfg.Enabled {
		return classify(FailureDisabled, fmt.Errorf("voice output is disabled"))
	}
	if onChunk == nil {
		return classify(FailureInvalidAudio, fmt.Errorf("stream callback is nil"))
	}
	sentences := SplitStreamSentences(text, minChars)
	if len(sentences) == 0 {
		return classify(FailureInvalidAudio, fmt.Errorf("synthesis text is empty"))
	}

	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Buffer size 1 provides exact 1-ahead prefetch without over-synthesizing on barge-in.
	ch := make(chan prefetchedChunk, 1)
	go func() {
		defer close(ch)
		for _, sent := range sentences {
			if streamCtx.Err() != nil {
				return
			}
			sentReq := req
			sentReq.Text = sent
			res, err := s.Synthesize(streamCtx, sentReq)
			select {
			case ch <- prefetchedChunk{sentence: sent, res: res, err: err}:
			case <-streamCtx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()

	idx := 0
	for item := range ch {
		if item.err != nil {
			return item.err
		}
		if err := streamCtx.Err(); err != nil {
			return err
		}
		if err := onChunk(idx, item.sentence, item.res); err != nil {
			cancel()
			return err
		}
		idx++
	}
	return streamCtx.Err()
}

// IsVoiceChannel reports whether channel is a spoken voice/listen surface.
func IsVoiceChannel(channel string) bool {
	switch strings.ToLower(strings.TrimSpace(channel)) {
	case "listen", "voice":
		return true
	default:
		return false
	}
}

// SpeechStylePromptHint returns an optional one-line spoken-cadence instruction
// scoped strictly to voice/listen channels. Returns "" on non-voice channels
// (telegram, web, api, agency, cron) or when style is empty/"normal".
func SpeechStylePromptHint(style, channel string) string {
	if !IsVoiceChannel(channel) {
		return ""
	}
	switch strings.ToLower(strings.TrimSpace(style)) {
	case "staccato":
		return "Spoken reply style: use short, clipped, staccato sentences (3-8 words each) for fast speech playback."
	case "concise":
		return "Spoken reply style: keep answers brief and conversational (1-3 short sentences) for speech playback."
	default:
		return ""
	}
}
