package llm

import (
	"context"

	"github.com/rs/zerolog/log"
)

// Periodic token/rune-sequence repetition detector for local LLM streams (#361).
//
// Why sequence periodicity instead of a word list or a low fixed max_tokens cap:
//   - A low fixed cap cuts off legitimate long outputs while thousands of context
//     tokens remain free.
//   - A runaway model emits a short repeating cycle (e.g. "/" 6144 times, or a
//     short token group repeated endlessly). Detecting exact suffix periodicity
//     on the emitted sequence catches runaways in ~128-256 runes regardless of
//     vocabulary, language, or tokenisation, while allowing long prose, tables,
//     number lists, and code with similar lines to finish uninterrupted.
const (
	repetitionWindowRunes       = 2048
	repetitionMaxPeriodRunes    = 128
	repetitionCheckStrideRunes  = 16
	repetitionMinPeriod1Repeats = 128
	repetitionMinShortRepeats   = 32
	repetitionMinShortRunRunes  = 160
	repetitionMinLongRepeats    = 12
	repetitionMinLongRunRunes   = 256
)

// RepetitionMatch describes a detected periodic loop at the tail of a stream.
type RepetitionMatch struct {
	PeriodRunes int
	Repeats     int
	RunRunes    int
}

// streamRepetitionDetector tracks a sliding window of emitted runes and detects
// sustained short-period exact repetition at the stream tail.
type streamRepetitionDetector struct {
	buf           []rune
	sinceLastScan int
}

func (d *streamRepetitionDetector) Observe(delta string) (RepetitionMatch, bool) {
	if delta == "" {
		return RepetitionMatch{}, false
	}
	added := 0
	for _, r := range delta {
		d.buf = append(d.buf, r)
		added++
	}
	// Keep memory bounded while retaining the full analysis window.
	if len(d.buf) > repetitionWindowRunes*2 {
		copy(d.buf, d.buf[len(d.buf)-repetitionWindowRunes:])
		d.buf = d.buf[:repetitionWindowRunes]
	}
	d.sinceLastScan += added
	if len(d.buf) < repetitionMinPeriod1Repeats {
		return RepetitionMatch{}, false
	}
	if d.sinceLastScan < repetitionCheckStrideRunes {
		return RepetitionMatch{}, false
	}
	d.sinceLastScan = 0
	return d.detect()
}

func (d *streamRepetitionDetector) detect() (RepetitionMatch, bool) {
	n := len(d.buf)
	maxP := min(repetitionMaxPeriodRunes, n/2)
	for p := 1; p <= maxP; p++ {
		// Fast reject: if the latest rune does not match p runes back, this
		// period cannot repeat at the tail.
		if d.buf[n-1] != d.buf[n-1-p] {
			continue
		}
		matchRun := 1
		for i := 1; i < n-p; i++ {
			if d.buf[n-1-i] != d.buf[n-1-i-p] {
				break
			}
			matchRun++
		}
		runLen := matchRun + p
		repeats := runLen / p
		if meetsRepetitionThreshold(p, repeats, runLen) {
			return RepetitionMatch{
				PeriodRunes: p,
				Repeats:     repeats,
				RunRunes:    runLen,
			}, true
		}
	}
	return RepetitionMatch{}, false
}

func meetsRepetitionThreshold(period, repeats, runLen int) bool {
	switch {
	case period == 1:
		return repeats >= repetitionMinPeriod1Repeats
	case period <= 8:
		return repeats >= repetitionMinShortRepeats && runLen >= repetitionMinShortRunRunes
	default:
		return repeats >= repetitionMinLongRepeats && runLen >= repetitionMinLongRunRunes
	}
}

// localStreamGuards runs independent repetition detectors across the three
// output channels of an assistant turn so a runaway in any channel is caught
// without cross-channel interference.
type localStreamGuards struct {
	content   streamRepetitionDetector
	reasoning streamRepetitionDetector
	toolArgs  streamRepetitionDetector
	totalByte int
}

func (g *localStreamGuards) Observe(channel, delta string) (RepetitionMatch, bool) {
	if delta == "" {
		return RepetitionMatch{}, false
	}
	g.totalByte += len(delta)
	switch channel {
	case "reasoning":
		return g.reasoning.Observe(delta)
	case "tool_args":
		return g.toolArgs.Observe(delta)
	default:
		return g.content.Observe(delta)
	}
}

func recordStreamRepetitionStopped(ctx context.Context, provider, model, channel string, m RepetitionMatch, outputBytes int) {
	log.Warn().
		Str("provider", provider).
		Str("model", model).
		Str("channel", channel).
		Int("period_runes", m.PeriodRunes).
		Int("repeats", m.Repeats).
		Int("run_runes", m.RunRunes).
		Int("output_bytes", outputBytes).
		Msg("stopped local stream early due to token repetition")

	if obs := InferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent("stream_repetition_stopped", "warning",
			"stopped local generation early due to repeated token loop",
			"The output stream repeated a short token sequence, so the client cancelled generation early instead of letting it burn the context window.",
			map[string]any{
				"provider":     provider,
				"model":        model,
				"channel":      channel,
				"period_runes": m.PeriodRunes,
				"repeats":      m.Repeats,
				"run_runes":    m.RunRunes,
				"output_bytes": outputBytes,
				"reason_code":  "stream_repetition_detected",
			})
	}
}
