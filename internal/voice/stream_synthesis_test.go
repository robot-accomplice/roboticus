package voice

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
)

type stubStreamSynth struct {
	calls atomic.Int32
}

func (s *stubStreamSynth) Synthesize(ctx context.Context, req SynthesisRequest) (*SynthesisResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.calls.Add(1)
	return &SynthesisResult{Audio: []byte("audio:" + req.Text), Format: AudioWav}, nil
}

func TestSplitStreamSentences_CoalescesShortFragmentsAndPreservesTitles(t *testing.T) {
	text := "OK. Dr. Priya is ready for the meeting. Check the calendar now!"
	chunks := SplitStreamSentences(text, 24)
	if len(chunks) != 2 {
		t.Fatalf("expected 2 chunks, got %d: %#v", len(chunks), chunks)
	}
	if !strings.Contains(chunks[0], "Dr. Priya") {
		t.Fatalf("title abbreviation must not split, got %#v", chunks)
	}
}

func TestSynthesizeStream_StreamsAndHonorsBargeInCancel(t *testing.T) {
	synth := &stubStreamSynth{}
	svc := NewServiceWithBackends(Config{Enabled: true}, nil, synth)

	text := "First sentence is long enough to emit cleanly. Second sentence is also long enough to emit cleanly. Third sentence should be cancelled by barge-in."
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var played []string
	err := svc.SynthesizeStream(ctx, text, SynthesisRequest{}, 24, func(idx int, sentence string, res *SynthesisResult) error {
		played = append(played, sentence)
		if idx == 0 {
			cancel() // simulate barge-in after first sentence
		}
		return nil
	})
	if err == nil {
		t.Fatalf("expected context cancellation error on barge-in")
	}
	if len(played) != 1 {
		t.Fatalf("expected playback to stop after first sentence on barge-in, got %d", len(played))
	}
}

func TestSpeechStylePromptHint_ScopedToVoiceAndListenOnly(t *testing.T) {
	if got := SpeechStylePromptHint("staccato", "listen"); !strings.Contains(got, "staccato") {
		t.Fatalf("expected staccato hint on listen channel, got %q", got)
	}
	if got := SpeechStylePromptHint("concise", "voice"); !strings.Contains(got, "brief") {
		t.Fatalf("expected concise hint on voice channel, got %q", got)
	}
	for _, ch := range []string{"telegram", "web", "api", "agency", "cron", ""} {
		if got := SpeechStylePromptHint("staccato", ch); got != "" {
			t.Fatalf("non-voice channel %q must not receive speech style hint, got %q", ch, got)
		}
	}
	if got := SpeechStylePromptHint("", "listen"); got != "" {
		t.Fatalf("empty style must disable hint, got %q", got)
	}
	if got := SpeechStylePromptHint("normal", "listen"); got != "" {
		t.Fatalf("normal style must disable hint, got %q", got)
	}
}

func TestSentenceAccumulator_StreamsIncrementallyAndPreservesAbbreviations(t *testing.T) {
	acc := NewSentenceAccumulator(20)
	var emitted []string

	// Title abbreviation must not prematurely split the first sentence.
	for _, tok := range []string{"Hello ", "Dr. ", "Priya, ", "welcome ", "back."} {
		emitted = append(emitted, acc.Push(tok)...)
	}
	if len(emitted) != 0 {
		t.Fatalf("expected no emit before trailing boundary, got %#v", emitted)
	}

	// Trailing space after terminal punctuation completes sentence 1 immediately,
	// before sentence 2 has even finished streaming.
	emitted = append(emitted, acc.Push(" ")...)
	if len(emitted) != 1 || emitted[0] != "Hello Dr. Priya, welcome back." {
		t.Fatalf("expected first sentence to emit incrementally, got %#v", emitted)
	}

	// Stream a second sentence and short tail, then Flush.
	emitted = append(emitted, acc.Push("The sky is clear today. ")...)
	if len(emitted) != 2 || emitted[1] != "The sky is clear today." {
		t.Fatalf("expected second sentence to emit incrementally, got %#v", emitted)
	}
	if extra := acc.Push("Enjoy"); len(extra) != 0 {
		t.Fatalf("expected short tail not to emit before Flush, got %#v", extra)
	}
	if tail := acc.Flush(); tail != "Enjoy" {
		t.Fatalf("expected Flush to return remaining tail, got %q", tail)
	}
}
