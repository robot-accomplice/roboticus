package voice

import "testing"

func TestParseWhisperCPPJSON_TextAndSegments(t *testing.T) {
	text, lang, _, confidence, err := parseWhisperCPPJSON([]byte(`{
		"result": {"language": "en"},
		"transcription": [
			{"text": " hello", "confidence": 0.7},
			{"text": " world", "confidence": 0.9}
		]
	}`))
	if err != nil {
		t.Fatalf("parseWhisperCPPJSON: %v", err)
	}
	if text != "hello world" {
		t.Fatalf("text = %q", text)
	}
	if lang != "en" {
		t.Fatalf("language = %q", lang)
	}
	if confidence < 0.79 || confidence > 0.81 {
		t.Fatalf("confidence = %v", confidence)
	}
}

func TestResolveWhisperCPPExecutable_RejectsMissingConfiguredPath(t *testing.T) {
	_, err := ResolveWhisperCPPExecutable("/definitely/not/whisper-cli")
	if err == nil {
		t.Fatal("expected missing configured path to fail")
	}
}
