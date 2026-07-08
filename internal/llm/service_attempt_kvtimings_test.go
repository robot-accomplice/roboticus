package llm

import "testing"

func TestLocalKVTimings(t *testing.T) {
	// A bundled llama.cpp response carries a timings object with KV-cache stats.
	local := []byte(`{"id":"chatcmpl-1","model":"local","choices":[{"message":{"content":"ok"}}],` +
		`"usage":{"prompt_tokens":4396,"completion_tokens":8},` +
		`"timings":{"cache_n":3447,"prompt_n":949,"prompt_ms":11748.085,"predicted_n":8}}`)
	cacheN, promptN, promptMs, ok := localKVTimings(local)
	if !ok || cacheN != 3447 || promptN != 949 || promptMs != 11748.085 {
		t.Fatalf("local: got (cache_n=%d prompt_n=%d prompt_ms=%v ok=%v), want (3447 949 11748.085 true)", cacheN, promptN, promptMs, ok)
	}

	// A cloud response has no timings object -> ok=false, no false zeros surfaced.
	cloud := []byte(`{"id":"chatcmpl-2","model":"gpt-4o-mini","choices":[{"message":{"content":"hi"}}],"usage":{"prompt_tokens":10,"completion_tokens":3}}`)
	if _, _, _, ok := localKVTimings(cloud); ok {
		t.Errorf("cloud response should report ok=false (no timings object)")
	}

	// Empty / malformed input is safe.
	if _, _, _, ok := localKVTimings(nil); ok {
		t.Errorf("nil input should report ok=false")
	}
	if _, _, _, ok := localKVTimings([]byte("not json")); ok {
		t.Errorf("malformed input should report ok=false")
	}
}
