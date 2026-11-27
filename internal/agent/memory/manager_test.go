package memory

import (
	"context"
	"strings"
	"testing"

	"kopos/internal/db"
	"kopos/internal/llm"
	"kopos/testutil"
)

func TestClassifyTurn_ToolUse(t *testing.T) {
	msgs := []llm.Message{
		{Role: "user", Content: "Read the file"},
		{Role: "assistant", Content: "I'll read the file."},
		{Role: "tool", Name: "read_file", Content: "file contents here"},
	}
	if got := classifyTurn(msgs); got != TurnToolUse {
		t.Errorf("got %v, want TurnToolUse", got)
	}
}

func TestClassifyTurn_Financial(t *testing.T) {
	msgs := []llm.Message{
		{Role: "user", Content: "Please transfer my balance from the wallet to send funds"},
	}
	if got := classifyTurn(msgs); got != TurnFinancial {
		t.Errorf("got %v, want TurnFinancial", got)
	}
}

func TestClassifyTurn_Creative(t *testing.T) {
	msgs := []llm.Message{
		{Role: "user", Content: "Create a poem about autumn"},
	}
	if got := classifyTurn(msgs); got != TurnCreative {
		t.Errorf("got %v, want TurnCreative", got)
	}
}

func TestClassifyTurn_Reasoning(t *testing.T) {
	msgs := []llm.Message{
		{Role: "user", Content: "What is the meaning of life?"},
	}
	if got := classifyTurn(msgs); got != TurnReasoning {
		t.Errorf("got %v, want TurnReasoning", got)
	}
}

func TestClassifyTurn_EmptyMessages(t *testing.T) {
	if got := classifyTurn(nil); got != TurnReasoning {
		t.Errorf("empty: got %v, want TurnReasoning", got)
	}
}

func TestExtractEntities(t *testing.T) {
	tests := []struct {
		input string
		count int
	}{
		{"Hello @alice and @bob", 2},
		{"@alice @alice @alice", 1}, // dedup
		{"No mentions here", 0},
		{"@user. @other!", 2}, // punctuation stripped
		{"@", 0},              // bare @ ignored
		{"", 0},
	}

	for _, tt := range tests {
		entities := extractEntities(tt.input)
		if len(entities) != tt.count {
			t.Errorf("extractEntities(%q) = %v (len %d), want %d", tt.input, entities, len(entities), tt.count)
		}
	}
}

// Relationship memory feeds recall and the agency's dormant-contact nudges, so
// every stored entity is treated as a real contact. On loyd the old
// capitalisation heuristic stored these words from operator messages with
// trust 0.8. Prose words must never become entities; only explicit @mentions do.
func TestExtractEntities_ProseWordsAreNeverEntities(t *testing.T) {
	for _, text := range []string{
		"I'm going to send it. Send it with me in CC'ed please.",
		"Which one? Ask Zack over Slack.",
		"Greetings Duncan, check outrider.ae for Sarah Chen.",
	} {
		if got := extractEntities(text); len(got) != 0 {
			t.Errorf("extractEntities(%q) = %v, want no entities from prose", text, got)
		}
	}
}

func TestExtractEntities_MentionsKeptBesideProse(t *testing.T) {
	got := extractEntities("@bob talked to Sarah Chen about the API")
	if len(got) != 1 || got[0] != "bob" {
		t.Errorf("got %v, want only the explicit mention [bob]", got)
	}
}

func TestExtractEntities_Cap(t *testing.T) {
	got := extractEntities("@a @b @c @d @e @f @g")
	if len(got) != maxEntitiesPerMessage {
		t.Errorf("got %d entities, want the cap %d: %v", len(got), maxEntitiesPerMessage, got)
	}
}

func TestSemanticKey_StableForSameContent(t *testing.T) {
	content := "the deployment uses Docker containers for isolation"
	k1 := semanticKey(content)
	k2 := semanticKey(content)
	if k1 != k2 {
		t.Errorf("same content should produce same key: %q != %q", k1, k2)
	}
}

func TestSemanticKey_DifferentForRephrase(t *testing.T) {
	k1 := semanticKey("the deployment uses Docker containers")
	k2 := semanticKey("the deployment uses Podman containers")
	if k1 == k2 {
		t.Error("different content should produce different keys")
	}
}

func TestSemanticKey_HumanReadablePrefix(t *testing.T) {
	content := "the deployment pipeline uses a three-stage process for reliability and safety"
	key := semanticKey(content)
	if !strings.HasPrefix(key, "the deployment pipeline") {
		t.Errorf("key should start with content prefix, got: %q", key)
	}
	// Key should contain the hash suffix.
	if !strings.Contains(key, "_") {
		t.Errorf("key should contain hash suffix separated by underscore, got: %q", key)
	}
}

func TestSubjectSimilarity_SameSubject(t *testing.T) {
	sim := subjectSimilarity("the deployment uses Docker containers", "the deployment uses Podman containers")
	if sim < 0.5 {
		t.Errorf("same subject should have high similarity, got %.4f", sim)
	}
}

func TestSubjectSimilarity_DifferentSubject(t *testing.T) {
	sim := subjectSimilarity("the deployment uses Docker containers", "the breakfast includes fresh fruit")
	if sim > 0.3 {
		t.Errorf("different subjects should have low similarity, got %.4f", sim)
	}
}

func TestIsToolFailure(t *testing.T) {
	failures := []string{
		"error: file not found",
		"Error: permission denied",
		"failed: connection refused",
		"fatal: segfault",
		`{"error": "bad request"}`,
		`{"err": "timeout"}`,
	}
	for _, f := range failures {
		if !isToolFailure(f) {
			t.Errorf("isToolFailure(%q) = false, want true", f)
		}
	}

	successes := []string{
		"file contents here",
		"operation completed successfully",
		"[]",
		"{}",
	}
	for _, s := range successes {
		if isToolFailure(s) {
			t.Errorf("isToolFailure(%q) = true, want false", s)
		}
	}
}

func TestExtractKnowledgeFacts(t *testing.T) {
	facts := extractKnowledgeFacts("billing-service", "Billing Service depends on Ledger Service for invoice settlement.")
	if len(facts) == 0 {
		t.Fatal("expected extracted facts")
	}
	found := false
	for _, fact := range facts {
		if fact.Relation == "depends_on" && fact.Subject == "Billing Service" && strings.Contains(fact.Object, "Ledger Service") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected depends_on fact, got %+v", facts)
	}
}

func TestStoreSemanticMemory_ExtractsKnowledgeFacts(t *testing.T) {
	store := testutil.TempStore(t)
	mgr := NewManager(DefaultConfig(), store)
	ctx := context.Background()

	mgr.storeSemanticMemory(ctx, "architecture", "billing-service", "Billing Service depends on Ledger Service for invoice settlement.", ProvenanceAsserted)

	var count int
	err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM knowledge_facts WHERE relation = 'depends_on' AND subject = 'Billing Service'`).Scan(&count)
	if err != nil {
		t.Fatalf("query knowledge_facts: %v", err)
	}
	if count == 0 {
		t.Fatal("expected knowledge fact to be persisted")
	}

	var indexed int
	err = store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM memory_index WHERE source_table = 'knowledge_facts'`).Scan(&indexed)
	if err != nil {
		t.Fatalf("query memory_index: %v", err)
	}
	if indexed == 0 {
		t.Fatal("expected knowledge facts to be indexed")
	}
}

func TestKnowledgeFactID_Stable(t *testing.T) {
	id1 := knowledgeFactID("semantic_memory", db.NewID(), "Billing Service", "depends_on", "Ledger Service")
	id2 := knowledgeFactID("semantic_memory", db.NewID(), "Billing Service", "depends_on", "Ledger Service")
	if id1 == id2 {
		t.Fatal("different source IDs should produce different fact IDs")
	}
	id3 := knowledgeFactID("semantic_memory", "sem-1", "Billing Service", "depends_on", "Ledger Service")
	id4 := knowledgeFactID("semantic_memory", "sem-1", "Billing Service", "depends_on", "Ledger Service")
	if id3 != id4 {
		t.Fatal("same inputs should produce same fact ID")
	}
}

func TestTruncate(t *testing.T) {
	if got := truncate("hello", 10); got != "hello" {
		t.Errorf("short: got %q", got)
	}
	if got := truncate("hello world", 5); got != "hello..." {
		t.Errorf("truncated: got %q", got)
	}
	if got := truncate("exact", 5); got != "exact" {
		t.Errorf("exact: got %q", got)
	}
}

func TestSummarizeToolOutput_JSONArray(t *testing.T) {
	got := summarizeToolOutput("web_search", `[{"title":"a"},{"title":"b"},{"title":"c"}]`)
	if got != "web_search: 3 items returned" {
		t.Errorf("array: got %q", got)
	}
}

func TestSummarizeToolOutput_EmptyArray(t *testing.T) {
	got := summarizeToolOutput("query_table", `[]`)
	if got != "query_table: 0 items returned" {
		t.Errorf("empty array: got %q", got)
	}
}

func TestSummarizeToolOutput_JSONError(t *testing.T) {
	got := summarizeToolOutput("query_table", `{"error":"table not found"}`)
	want := "query_table: error: table not found"
	if got != want {
		t.Errorf("error: got %q, want %q", got, want)
	}
}

func TestSummarizeToolOutput_JSONStatus(t *testing.T) {
	got := summarizeToolOutput("deploy", `{"status":"complete","id":"abc123"}`)
	if got != "deploy: status=complete" {
		t.Errorf("status: got %q", got)
	}
}

func TestSummarizeToolOutput_JSONKeys(t *testing.T) {
	got := summarizeToolOutput("api_call", `{"count":5,"name":"test","value":42}`)
	if got != "api_call: {count, name, value}" {
		t.Errorf("keys: got %q", got)
	}
}

func TestSummarizeToolOutput_PlainText(t *testing.T) {
	got := summarizeToolOutput("read_file", "hello world this is plain text")
	if got != "read_file: hello world this is plain text" {
		t.Errorf("plain: got %q", got)
	}
}

func TestSummarizeToolOutput_InvalidJSON(t *testing.T) {
	// Truncated JSON should NOT be stored as-is; fallback to plain truncation.
	content := `{"data": [1,2,3,`
	got := summarizeToolOutput("some_tool", content)
	want := "some_tool: " + content
	if got != want {
		t.Errorf("invalid json: got %q, want %q", got, want)
	}
}

func TestSummarizeToolOutput_LongContent(t *testing.T) {
	// Ensure output is capped at 150 chars.
	longErr := strings.Repeat("x", 200)
	got := summarizeToolOutput("tool", `{"error":"`+longErr+`"}`)
	if len(got) > 150 {
		t.Errorf("too long: len=%d, got %q", len(got), got)
	}
	if !strings.HasPrefix(got, "tool: error: ") {
		t.Errorf("wrong prefix: got %q", got)
	}
}

func TestExtractFirstSentence(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"Hello world. More text.", "Hello world"},
		{"Question? Answer.", "Question"},
		{"Short", "Short"},
		{"", ""},
	}
	for _, tt := range tests {
		got := extractFirstSentence(tt.input)
		if got != tt.want {
			t.Errorf("extractFirstSentence(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}

// KOP-177: a stored summary is the first 150 characters. For an HTML tool result those were the
// DOCTYPE and head tags, so memory kept boilerplate and lost the headline.
func TestSummarizeToolOutput_HTMLKeepsReadableTextNotMarkup(t *testing.T) {
	page := `<!DOCTYPE html><html><head><meta charset="utf-8"><style>.x{color:red}</style></head>` +
		`<body><div class="a"><h1>Headline about the event</h1><p>Body paragraph.</p></div></body></html>`
	got := summarizeToolOutput("http_fetch", page)
	if strings.Contains(got, "<") || strings.Contains(got, "DOCTYPE") {
		t.Errorf("summary kept markup: %q", got)
	}
	if !strings.Contains(got, "Headline about the event") {
		t.Errorf("summary lost the headline: %q", got)
	}
}
