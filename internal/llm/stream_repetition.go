package llm

import (
	"context"
	"strings"

	"github.com/rs/zerolog/log"
)

// Periodic token/rune-sequence repetition detector for local LLM streams (#361)
// plus sliding-window n-gram degeneration detection for growing/mutating loops (#406).
//
// Why sequence periodicity + n-gram density instead of a word list or a low fixed max_tokens cap:
//   - A low fixed cap cuts off legitimate long outputs while thousands of context
//     tokens remain free.
//   - A runaway model emits either a short repeating cycle (e.g. "/" 6144 times)
//     or a growing/mutating phrase loop (repeating a ~300-char prefix while
//     appending one extra word per line). Exact suffix periodicity catches short
//     cycles in ~128-256 runes; 8-word n-gram uniqueness catches growing loops
//     within ~240-600 words regardless of vocabulary or language, while allowing
//     long prose, tables, number lists, and code with similar lines to finish.
const (
	repetitionWindowRunes       = 2048
	repetitionMaxPeriodRunes    = 128
	repetitionCheckStrideRunes  = 16
	repetitionMinPeriod1Repeats = 128
	repetitionMinShortRepeats   = 32
	repetitionMinShortRunRunes  = 160
	repetitionMinLongRepeats    = 12
	repetitionMinLongRunRunes   = 256

	repetitionNgramWindowRunes = 6144
	repetitionNgramCheckStride = 512
	ngramTupleSize             = 8
	ngramMinWords              = 240
	ngramMinMaxRepeats         = 8
	ngramMaxUniqueDenom        = 2 // trigger when unique < total/2 (<50% unique 8-grams) with maxRepeats >= 8
)

// RepetitionMatch describes a detected periodic or degenerate loop at the tail of a stream.
type RepetitionMatch struct {
	PeriodRunes int
	Repeats     int
	RunRunes    int
}

// streamRepetitionDetector tracks a sliding window of emitted runes and detects
// sustained short-period exact repetition and growing n-gram degeneration loops.
type streamRepetitionDetector struct {
	buf                []rune
	sinceLastScan      int
	sinceLastNgramScan int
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
	// Keep memory bounded while retaining the full n-gram analysis window.
	if len(d.buf) > repetitionNgramWindowRunes*2 {
		copy(d.buf, d.buf[len(d.buf)-repetitionNgramWindowRunes:])
		d.buf = d.buf[:repetitionNgramWindowRunes]
	}
	d.sinceLastScan += added
	d.sinceLastNgramScan += added
	if len(d.buf) >= repetitionMinPeriod1Repeats && d.sinceLastScan >= repetitionCheckStrideRunes {
		d.sinceLastScan = 0
		if m, hit := d.detect(); hit {
			return m, true
		}
	}
	if len(d.buf) >= repetitionWindowRunes && d.sinceLastNgramScan >= repetitionNgramCheckStride {
		d.sinceLastNgramScan = 0
		window := d.buf
		if len(window) > repetitionNgramWindowRunes {
			window = window[len(window)-repetitionNgramWindowRunes:]
		}
		if repeats, _, hit := hasDegenerateNgramLoop(string(window)); hit {
			return RepetitionMatch{
				PeriodRunes: 0,
				Repeats:     repeats,
				RunRunes:    len(window),
			}, true
		}
	}
	return RepetitionMatch{}, false
}

func (d *streamRepetitionDetector) detect() (RepetitionMatch, bool) {
	window := d.buf
	if len(window) > repetitionWindowRunes {
		window = window[len(window)-repetitionWindowRunes:]
	}
	n := len(window)
	maxP := min(repetitionMaxPeriodRunes, n/2)
	for p := 1; p <= maxP; p++ {
		// Fast reject: if the latest rune does not match p runes back, this
		// period cannot repeat at the tail.
		if window[n-1] != window[n-1-p] {
			continue
		}
		matchRun := 1
		for i := 1; i < n-p; i++ {
			if window[n-1-i] != window[n-1-i-p] {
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

// hasDegenerateNgramLoop reports whether text has collapsed into a repetitive
// phrase loop (including growing/mutating loops where each line appends a token
// so exact line or short-period matching never fires, #406).
func hasDegenerateNgramLoop(text string) (maxRepeats int, totalWords int, hit bool) {
	words := strings.Fields(text)
	totalWords = len(words)
	if totalWords < ngramMinWords {
		return 0, totalWords, false
	}
	totalGrams := totalWords - ngramTupleSize + 1
	if totalGrams <= 0 {
		return 0, totalWords, false
	}
	const maxInitialNgramCap = 1 << 16
	initialCap := totalGrams / 2
	if initialCap < 0 {
		initialCap = 0
	} else if initialCap > maxInitialNgramCap {
		initialCap = maxInitialNgramCap
	}
	counts := make(map[string]int, initialCap)
	var keyBuf strings.Builder
	for i := 0; i < totalGrams; i++ {
		keyBuf.Reset()
		for j := 0; j < ngramTupleSize; j++ {
			if j > 0 {
				keyBuf.WriteByte(' ')
			}
			keyBuf.WriteString(words[i+j])
		}
		k := keyBuf.String()
		c := counts[k] + 1
		counts[k] = c
		if c > maxRepeats {
			maxRepeats = c
		}
	}
	uniqueGrams := len(counts)
	if maxRepeats >= ngramMinMaxRepeats && uniqueGrams*ngramMaxUniqueDenom < totalGrams {
		return maxRepeats, totalWords, true
	}
	return maxRepeats, totalWords, false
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
