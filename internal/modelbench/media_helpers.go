// Code organization: part of package modelbench, split from media.go (~500-line cap).
package modelbench

import (
	"errors"
	"strings"
	"time"

	"roboticus/internal/camera"
	"roboticus/internal/video"
	"roboticus/internal/voice"
)

func passMediaBenchmark(result MediaBenchmarkResult) MediaBenchmarkResult {
	result.State = MediaBenchmarkStatePass
	result.Grade = QualitativeGradeFromFraction(result.Quality)
	if result.MediaServiceLatencyMs <= 0 {
		result.MediaServiceLatencyMs = 1
	}
	if result.TotalLatencyMs < result.MediaServiceLatencyMs+result.LLMLatencyMs {
		result.TotalLatencyMs = result.MediaServiceLatencyMs + result.LLMLatencyMs
	}
	if result.TotalLatencyMs <= 0 {
		result.TotalLatencyMs = 1
	}
	return result
}

func failMediaBenchmark(family MediaBenchmarkFamily, latency time.Duration, err error) MediaBenchmarkResult {
	return MediaBenchmarkResult{
		Family:         family,
		State:          MediaBenchmarkStateFail,
		Detail:         strings.TrimSpace(errorString(err)),
		Quality:        0,
		Grade:          QualitativeGradeFromFraction(0),
		TotalLatencyMs: maxInt64(1, latency.Milliseconds()),
		FailureClass:   mediaFailureClass(err),
	}
}

func mediaFailureClass(err error) string {
	var voiceErr *voice.Error
	if errors.As(err, &voiceErr) {
		return voiceErr.Class
	}
	var cameraErr *camera.Error
	if errors.As(err, &cameraErr) {
		return cameraErr.Class
	}
	var videoErr *video.Failure
	if errors.As(err, &videoErr) {
		return string(videoErr.Kind)
	}
	return "unknown"
}

func durationMillis(primary time.Duration, fallback time.Duration) int64 {
	if primary > 0 {
		return maxInt64(1, primary.Milliseconds())
	}
	if fallback > 0 {
		return maxInt64(1, fallback.Milliseconds())
	}
	return 1
}

func summedFrameBytes(frames []video.Frame) int64 {
	var total int64
	for _, frame := range frames {
		total += int64(len(frame.Data))
	}
	return total
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func errorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
