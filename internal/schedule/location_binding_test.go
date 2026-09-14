package schedule

import "testing"

// The operator's daily_weather_update cron carried the literal placeholder
// "current location", which Tomorrow.io resolved to Neenah WI (a provider
// default) instead of the operator's Geneva. Binding the placeholder to the
// configured home location at execution is the fix; these tests encode that
// the placeholder MUST become the real place, and that binding is a strict
// no-op without a configured home location.
func TestBindLocationPlaceholders(t *testing.T) {
	const home = "Geneva, Switzerland"
	cases := []struct {
		name    string
		content string
		home    string
		want    string
	}{
		{
			name:    "the operator's actual weather cron",
			content: `{"task":"web_search query=\"current weather in current location\" num_results=3"}`,
			home:    home,
			want:    `{"task":"web_search query=\"current weather in Geneva, Switzerland\" num_results=3"}`,
		},
		{
			name:    "case-insensitive placeholder",
			content: "forecast for Current Location tomorrow",
			home:    home,
			want:    "forecast for Geneva, Switzerland tomorrow",
		},
		{
			name:    "my current location variant binds",
			content: "weather at my current location",
			home:    home,
			want:    "weather at Geneva, Switzerland",
		},
		{
			name:    "my location variant binds",
			content: "sunset time for my location",
			home:    home,
			want:    "sunset time for Geneva, Switzerland",
		},
		{
			name:    "no home location is a strict no-op",
			content: "current weather in current location",
			home:    "",
			want:    "current weather in current location",
		},
		{
			name:    "whitespace-only home location is a strict no-op",
			content: "current weather in current location",
			home:    "   ",
			want:    "current weather in current location",
		},
		{
			name:    "content without a placeholder is unchanged",
			content: "current weather in Springfield",
			home:    home,
			want:    "current weather in Springfield",
		},
		{
			name:    "substring inside a larger word is not bound",
			content: "the recurrent locationless probe",
			home:    home,
			want:    "the recurrent locationless probe",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := BindLocationPlaceholders(tc.content, tc.home); got != tc.want {
				t.Errorf("BindLocationPlaceholders(%q, %q) = %q, want %q", tc.content, tc.home, got, tc.want)
			}
		})
	}
}
