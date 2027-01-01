package camera

import (
	"context"
	"errors"
	"testing"

	"roboticus/internal/llm"
)

const testFramePayload = "jpeg"

type fakeProvider struct {
	frame *Frame
	err   error
}

func (f fakeProvider) Capture(context.Context, CaptureRequest) (*Frame, error) {
	return f.frame, f.err
}

func TestService_CaptureRequiresEnabledProviderAndConsent(t *testing.T) {
	svc := NewService(Config{Enabled: false}, nil)
	_, err := svc.Capture(context.Background(), CaptureRequest{Consent: llm.ConsentGranted})
	var cErr *Error
	if !errors.As(err, &cErr) || cErr.Class != FailureDisabled {
		t.Fatalf("disabled error = %#v, want %s", err, FailureDisabled)
	}

	svc = NewService(Config{Enabled: true, RequireConsent: true}, map[string]Provider{
		DefaultProvider: fakeProvider{frame: &Frame{Data: []byte(testFramePayload)}},
	})
	_, err = svc.Capture(context.Background(), CaptureRequest{})
	if !errors.As(err, &cErr) || cErr.Class != FailureConsentDenied {
		t.Fatalf("missing consent error = %#v, want %s", err, FailureConsentDenied)
	}

	svc = NewService(Config{Enabled: true, RequireConsent: true}, nil)
	_, err = svc.Capture(context.Background(), CaptureRequest{Consent: llm.ConsentDenied})
	if !errors.As(err, &cErr) || cErr.Class != FailureConsentDenied {
		t.Fatalf("denied consent error = %#v, want %s before provider resolution", err, FailureConsentDenied)
	}
}

func TestService_CaptureProducesCanonicalCameraFramePart(t *testing.T) {
	svc := NewService(Config{Enabled: true, RequireConsent: true}, map[string]Provider{
		DefaultProvider: fakeProvider{frame: &Frame{
			Data:        []byte(testFramePayload),
			ContentType: llm.MediaTypeImageJPEG,
			Width:       640,
			Height:      480,
			DeviceID:    "front",
		}},
	})
	result, err := svc.Capture(context.Background(), CaptureRequest{
		Consent:   llm.ConsentGranted,
		Retention: llm.RetentionEphemeral,
		Purpose:   "user requested snapshot",
	})
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}
	part := result.ContentPart
	if part.Type != llm.ContentPartCameraFrame {
		t.Fatalf("part type = %q", part.Type)
	}
	if part.Consent != llm.ConsentGranted || part.Retention != llm.RetentionEphemeral {
		t.Fatalf("part policy not preserved: %#v", part)
	}
	if part.Data != "" {
		t.Fatalf("camera content part must not inline raw frame data")
	}
	if part.StorageRef == "" {
		t.Fatalf("ephemeral storage ref should be present when no provider storage ref exists")
	}
	if err := llm.ValidateContentPart(part); err != nil {
		t.Fatalf("ValidateContentPart: %v", err)
	}
}

func TestService_CaptureRejectsOversizedFrame(t *testing.T) {
	svc := NewService(Config{Enabled: true, RequireConsent: true, MaxCaptureBytes: 2}, map[string]Provider{
		DefaultProvider: fakeProvider{frame: &Frame{Data: []byte(testFramePayload)}},
	})
	_, err := svc.Capture(context.Background(), CaptureRequest{Consent: llm.ConsentGranted})
	var cErr *Error
	if !errors.As(err, &cErr) || cErr.Class != FailureOversized {
		t.Fatalf("error = %#v, want %s", err, FailureOversized)
	}
}
