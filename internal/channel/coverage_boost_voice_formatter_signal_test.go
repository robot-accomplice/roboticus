// Code organization: test file split by responsibility (~500-line cap).

package channel

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// voice.go -- transport-only compatibility adapter
// ---------------------------------------------------------------------------

func TestVoiceAdapter_TranscribeIsTransportOnly(t *testing.T) {
	v := NewVoiceAdapter(VoiceConfig{APIBaseURL: "http://127.0.0.1", APIKey: "test-key"})
	_, err := v.Transcribe(context.Background(), []byte("bad"), AudioWav)
	if !errors.Is(err, ErrVoiceAdapterTransportOnly) {
		t.Fatalf("error = %v, want ErrVoiceAdapterTransportOnly", err)
	}
}

func TestVoiceAdapter_SynthesizeIsTransportOnly(t *testing.T) {
	v := NewVoiceAdapter(VoiceConfig{APIBaseURL: "http://127.0.0.1", APIKey: "test-key"})
	_, err := v.Synthesize(context.Background(), "test")
	if !errors.Is(err, ErrVoiceAdapterTransportOnly) {
		t.Fatalf("error = %v, want ErrVoiceAdapterTransportOnly", err)
	}
	tc, sc := v.Stats()
	if tc != 0 || sc != 0 {
		t.Errorf("stats = %d, %d", tc, sc)
	}
}

func TestVoiceAdapter_ConfigDefaults(t *testing.T) {
	v := NewVoiceAdapter(VoiceConfig{})
	if v.cfg.STTModel != "whisper-large-v3" {
		t.Errorf("STTModel = %q", v.cfg.STTModel)
	}
	if v.cfg.TTSModel != "tts-1" {
		t.Errorf("TTSModel = %q", v.cfg.TTSModel)
	}
	if v.cfg.TTSVoice != "alloy" {
		t.Errorf("TTSVoice = %q", v.cfg.TTSVoice)
	}
	if v.cfg.SampleRate != 16000 {
		t.Errorf("SampleRate = %d", v.cfg.SampleRate)
	}
}

// ---------------------------------------------------------------------------
// formatter.go -- WhatsApp headers, Signal detailed paths
// ---------------------------------------------------------------------------

func TestWhatsAppFormatter_HeaderConversion(t *testing.T) {
	f := &WhatsAppFormatter{}
	result := f.Format("# Main Title\n## Subtitle\nRegular line")
	if !strings.Contains(result, "*Main Title*") {
		t.Error("should convert # header to bold")
	}
	if !strings.Contains(result, "*Subtitle*") {
		t.Error("should convert ## header to bold")
	}
}

func TestSignalFormatter_StripHeadersNested(t *testing.T) {
	f := &SignalFormatter{}
	result := f.Format("# # Nested header")
	if strings.HasPrefix(result, "# ") {
		t.Error("should strip header markers")
	}
}

func TestSignalFormatter_ExtractsURLs(t *testing.T) {
	f := &SignalFormatter{}
	result := f.Format("[link](https://example.com)")
	if !strings.Contains(result, "https://example.com") {
		t.Error("should extract URL from link syntax")
	}
}

// ---------------------------------------------------------------------------
// signal.go -- rpcCall error response, non-OK status, webhook edge cases
// ---------------------------------------------------------------------------

func TestSignalRPC_ErrorResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","error":{"code":-1,"message":"daemon error"},"id":1}`))
	}))
	defer srv.Close()

	a := NewSignalAdapterWithHTTP(SignalConfig{
		PhoneNumber:    "+15551234567",
		DaemonURL:      srv.URL,
		AllowedNumbers: []string{"+15559999999"},
	}, srv.Client())

	err := a.Send(context.Background(), OutboundMessage{RecipientID: "+15559999999", Content: "test"})
	if err == nil {
		t.Fatal("expected error from rpc error response")
	}
	if !strings.Contains(err.Error(), "daemon error") {
		t.Errorf("error = %q, should contain 'daemon error'", err.Error())
	}
}

func TestSignalRPC_NonOKStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		_, _ = w.Write([]byte(`internal error`))
	}))
	defer srv.Close()

	a := NewSignalAdapterWithHTTP(SignalConfig{
		PhoneNumber:    "+15551234567",
		DaemonURL:      srv.URL,
		AllowedNumbers: []string{"+15559999999"},
	}, srv.Client())

	err := a.Send(context.Background(), OutboundMessage{RecipientID: "+15559999999", Content: "test"})
	if err == nil {
		t.Fatal("expected error for 500 status")
	}
}

func TestSignalProcessWebhook_InvalidJSON(t *testing.T) {
	a := NewSignalAdapter(SignalConfig{PhoneNumber: "+15551234567"})
	_, err := a.ProcessWebhook([]byte(`{bad`))
	if err == nil {
		t.Fatal("expected error for invalid JSON")
	}
}

func TestSignalProcessWebhook_NoDataMessage(t *testing.T) {
	a := NewSignalAdapter(SignalConfig{PhoneNumber: "+15551234567"})
	msg, err := a.ProcessWebhook([]byte(`{"envelope":{"sourceNumber":"+15559999999","timestamp":1700000000}}`))
	if err != nil {
		t.Fatal(err)
	}
	if msg != nil {
		t.Fatal("expected nil for missing dataMessage")
	}
}

func TestSignalProcessWebhook_SourceFallback(t *testing.T) {
	a := NewSignalAdapter(SignalConfig{
		PhoneNumber:    "+15551234567",
		AllowedNumbers: []string{"uuid-source"},
	})
	msg, err := a.ProcessWebhook([]byte(`{"envelope":{"source":"uuid-source","timestamp":1700000000,"dataMessage":{"message":"hi"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if msg == nil || msg.SenderID != "uuid-source" {
		t.Fatalf("expected sender 'uuid-source', got %v", msg)
	}
}

// ---------------------------------------------------------------------------
// Signal rate limit on Send
// ---------------------------------------------------------------------------

func TestSignalSend_RateLimitExceeded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","result":{},"id":1}`))
	}))
	defer srv.Close()

	a := NewSignalAdapterWithHTTP(SignalConfig{
		PhoneNumber:    "+15551234567",
		DaemonURL:      srv.URL,
		AllowedNumbers: []string{"+15559999999"},
	}, srv.Client())

	// Exhaust the rate limiter (30 per minute by default).
	for i := 0; i < 30; i++ {
		_ = a.Send(context.Background(), OutboundMessage{
			RecipientID: "+15559999999",
			Content:     "test",
		})
	}

	// 31st should hit rate limit.
	err := a.Send(context.Background(), OutboundMessage{
		RecipientID: "+15559999999",
		Content:     "one more",
	})
	if err == nil {
		t.Fatal("expected rate limit error")
	}
	if !strings.Contains(err.Error(), "rate limit") {
		t.Errorf("error = %q, expected 'rate limit'", err.Error())
	}
}
