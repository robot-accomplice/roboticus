package memory

import "testing"

// Regression for the cron-job confabulation root cause: tool outputs recording
// volatile state mutations, failures, empty results, or transport noise must not
// be persisted as durable recallable memory (where retrieval later resurfaces
// them as current facts). Substantive observations must still be stored.
func TestShouldSkipVolatileToolEventMemory(t *testing.T) {
	skip := []string{
		`cron: Created cron job "run-health-check-and" (id=4f85d72a)`,
		"cron: Deleted cron job daily_security_briefing",
		"task: cancelled task t-bounty-1",
		"Error: tool unavailable",
		"search_memories: No memories found matching 'x'",
		"list-skills: [Tool list-available-skills rejected]: disabled",
		"http_fetch: HTTP/1.1 200 OK\nServer: cloudflare",
		"HTTP 200 OK",
		"",
	}
	for _, s := range skip {
		if !shouldSkipVolatileToolEventMemory(s) {
			t.Errorf("expected volatile/noise tool event to be skipped: %q", s)
		}
	}
	keep := []string{
		"http_fetch: The current ETH price is $2000 per CoinGecko.",
		"get_weather: Geneva is 12C and raining this afternoon.",
		"read_records: The user's stored seat preference is 14C.",
	}
	for _, s := range keep {
		if shouldSkipVolatileToolEventMemory(s) {
			t.Errorf("substantive observation must NOT be skipped: %q", s)
		}
	}
}
