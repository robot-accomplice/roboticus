package omni_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/omni"
)

func TestOmniClient_InitPrefillDecodeAndBreak(t *testing.T) {
	var initGot omni.InitRequest
	var prefillGot omni.PrefillRequest
	broke := false

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case "/v1/stream/omni_init":
			_ = json.NewDecoder(r.Body).Decode(&initGot)
			_, _ = w.Write([]byte(`{"success":true}`))
		case "/v1/stream/prefill":
			_ = json.NewDecoder(r.Body).Decode(&prefillGot)
			_, _ = w.Write([]byte(`{"success":true}`))
		case "/v1/stream/decode":
			w.Header().Set("Content-Type", "text/event-stream")
			flusher, _ := w.(http.Flusher)
			events := []string{
				`{"content":"Hello ","stop":false,"is_listen":false,"end_of_turn":false}`,
				`{"content":"Jon.","stop":false,"is_listen":false,"end_of_turn":false}`,
				`{"content":"","stop":true,"is_listen":false,"end_of_turn":true}`,
			}
			for _, ev := range events {
				_, _ = fmt.Fprintf(w, "data: %s\n\n", ev)
				if flusher != nil {
					flusher.Flush()
				}
			}
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		case "/v1/stream/break":
			broke = true
			_, _ = w.Write([]byte(`{"success":true}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := &omni.Client{BaseURL: srv.URL}
	ctx := context.Background()

	if err := c.Health(ctx); err != nil {
		t.Fatalf("Health: %v", err)
	}
	if err := c.Init(ctx, omni.InitRequest{MediaType: 2, UseTTS: true, DuplexMode: true, VisionBackend: "metal"}); err != nil {
		t.Fatalf("Init: %v", err)
	}
	if !initGot.DuplexMode || initGot.VisionBackend != "metal" {
		t.Fatalf("unexpected init payload: %+v", initGot)
	}
	if err := c.Prefill(ctx, omni.PrefillRequest{AudioPathPrefix: "/tmp/a.wav", ImgPathPrefix: "/tmp/f.jpg", Text: "Hi", Cnt: 1}); err != nil {
		t.Fatalf("Prefill: %v", err)
	}
	if prefillGot.Cnt != 1 || prefillGot.ImgPathPrefix != "/tmp/f.jpg" {
		t.Fatalf("unexpected prefill payload: %+v", prefillGot)
	}

	var streamed int
	text, isListen, err := c.DecodeStream(ctx, omni.DecodeRequest{RoundIdx: 1}, func(ev omni.DecodeEvent) {
		streamed++
	})
	if err != nil {
		t.Fatalf("DecodeStream: %v", err)
	}
	if text != "Hello Jon." || isListen || streamed != 3 {
		t.Fatalf("DecodeStream = (%q, %v, %d), want (Hello Jon., false, 3)", text, isListen, streamed)
	}
	if err := c.Break(ctx); err != nil || !broke {
		t.Fatalf("Break: err=%v broke=%v", err, broke)
	}
}

func TestBuildArgs_ConfigDrivenWithExtraArgs(t *testing.T) {
	cfg := core.ListenOmniConfig{
		ServerURL: "http://127.0.0.1:19095",
		ModelPath: "/models/LCO-MiniCPM-o-5_5-DERISKED-Q4_K_M.gguf",
		ExtraArgs: []string{"--flash-attn", "on"},
	}
	args, err := omni.BuildArgs(cfg)
	if err != nil {
		t.Fatalf("BuildArgs: %v", err)
	}
	for _, want := range []string{"-m", cfg.ModelPath, "--port", "19095", "--flash-attn", "on"} {
		if !slices.Contains(args, want) {
			t.Fatalf("args %v missing %q", args, want)
		}
	}
}
