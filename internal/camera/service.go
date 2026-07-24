package camera

import (
	"context"
	"fmt"
	"strings"
	"time"

	"roboticus/internal/llm"
)

type Service struct {
	cfg       Config
	providers map[string]Provider
	now       func() time.Time
}

// ServiceOption customizes a Service at construction.
type ServiceOption func(*Service)

// WithClock overrides the wall clock the service reads to measure capture latency.
// Production uses time.Now; it exists so tests can make CaptureResult.Latency a
// deterministic, non-zero value and thereby pin that the latency is actually recorded.
func WithClock(now func() time.Time) ServiceOption {
	return func(s *Service) {
		if now != nil {
			s.now = now
		}
	}
}

func NewService(cfg Config, providers map[string]Provider, opts ...ServiceOption) *Service {
	cfg = DefaultConfig(cfg)
	copied := make(map[string]Provider, len(providers))
	for name, provider := range providers {
		if strings.TrimSpace(name) == "" || provider == nil {
			continue
		}
		copied[strings.ToLower(strings.TrimSpace(name))] = provider
	}
	svc := &Service{cfg: cfg, providers: copied, now: time.Now}
	for _, opt := range opts {
		opt(svc)
	}
	return svc
}

func (s *Service) Capture(ctx context.Context, req CaptureRequest) (*CaptureResult, error) {
	if s == nil {
		return nil, classify(FailureUnavailable, fmt.Errorf("camera service is nil"))
	}
	if !s.cfg.Enabled {
		return nil, classify(FailureDisabled, fmt.Errorf("camera capture is disabled"))
	}

	providerName := strings.ToLower(strings.TrimSpace(firstNonEmpty(req.Provider, s.cfg.DefaultProvider)))
	consent := normalizeConsent(req.Consent)
	if consent == llm.ConsentDenied {
		return nil, classify(FailureConsentDenied, fmt.Errorf("camera capture was denied"))
	}
	if s.cfg.RequireConsent && consent != llm.ConsentGranted {
		return nil, classify(FailureConsentDenied, fmt.Errorf("camera capture requires explicit consent"))
	}

	provider := s.providers[providerName]
	if provider == nil {
		return nil, classify(FailureUnavailable, fmt.Errorf("camera provider %q is unavailable", providerName))
	}

	retention := normalizeRetention(req.Retention, s.cfg.DefaultRetention)
	if err := validateRetention(retention); err != nil {
		return nil, err
	}
	req.Provider = providerName
	req.DeviceID = firstNonEmpty(req.DeviceID, s.cfg.DefaultDeviceID)
	req.Source = firstNonEmpty(req.Source, llm.SourceCamera)
	req.Consent = consent
	req.Retention = retention
	req.MaxBytes = firstNonZero(req.MaxBytes, s.cfg.MaxCaptureBytes)

	start := s.now()
	frame, err := provider.Capture(ctx, req)
	if err != nil {
		return nil, classify(FailureCaptureFailed, err)
	}
	if frame == nil {
		return nil, classify(FailureCaptureFailed, fmt.Errorf("camera provider returned no frame"))
	}
	frame.Provider = firstNonEmpty(frame.Provider, providerName)
	frame.DeviceID = firstNonEmpty(frame.DeviceID, req.DeviceID)
	frame.Source = firstNonEmpty(frame.Source, req.Source)
	if frame.CapturedAt.IsZero() {
		frame.CapturedAt = time.Now().UTC()
	}
	if frame.ContentType == "" {
		frame.ContentType = DefaultFrameMime
	}
	if len(frame.Data) == 0 && strings.TrimSpace(frame.StorageRef) == "" {
		return nil, classify(FailureCaptureFailed, fmt.Errorf("camera provider returned neither frame data nor storage reference"))
	}
	if req.MaxBytes > 0 && int64(len(frame.Data)) > req.MaxBytes {
		return nil, classify(FailureOversized, fmt.Errorf("camera frame size %d exceeds limit %d", len(frame.Data), req.MaxBytes))
	}

	part := cameraContentPart(req, *frame)
	if err := llm.ValidateContentPart(part); err != nil {
		return nil, classify(FailureInvalidRequest, err)
	}
	return &CaptureResult{
		Frame:       *frame,
		ContentPart: part,
		Latency:     s.now().Sub(start),
	}, nil
}

func cameraContentPart(req CaptureRequest, frame Frame) llm.ContentPart {
	part := llm.ContentPart{
		Type:       llm.ContentPartCameraFrame,
		Name:       firstNonEmpty(frame.DeviceID, req.DeviceID, DefaultFrameName),
		MediaType:  frame.ContentType,
		SizeBytes:  int64(len(frame.Data)),
		Source:     firstNonEmpty(frame.Source, req.Source, llm.SourceCamera),
		Provenance: llm.ProvenanceAgentCaptured,
		StorageRef: frame.StorageRef,
		Consent:    req.Consent,
		Retention:  req.Retention,
	}
	if part.StorageRef == "" && len(frame.Data) > 0 {
		part.StorageRef = fmt.Sprintf(EphemeralStorageFmt, frame.CapturedAt.UnixNano())
	}
	if frame.Width > 0 && frame.Height > 0 {
		part.Detail = fmt.Sprintf(FrameDimensionFmt, frame.Width, frame.Height)
	}
	return part
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func firstNonZero(values ...int64) int64 {
	for _, value := range values {
		if value != 0 {
			return value
		}
	}
	return 0
}
