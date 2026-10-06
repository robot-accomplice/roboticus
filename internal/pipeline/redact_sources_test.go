package pipeline

import (
	"strings"
	"testing"
)

func TestRedactSourceForLog_StripsSecretsAndUserinfo(t *testing.T) {
	cases := []struct {
		in        string
		wantHas   string
		wantNotIn []string
	}{
		{
			in:        "https://newsapi.org/v2/everything?q=iran&apikey=deadbeefsecret",
			wantHas:   "https://newsapi.org/v2/everything",
			wantNotIn: []string{"apikey", "deadbeefsecret", "?"},
		},
		{
			in:        "https://user:p4ssw0rd@example.com/path",
			wantHas:   "https://example.com/path",
			wantNotIn: []string{"p4ssw0rd", "user:", "@"},
		},
		{
			in:        "https://www.meteoswiss.admin.ch/weather/springfield.html",
			wantHas:   "https://www.meteoswiss.admin.ch/weather/springfield.html",
			wantNotIn: []string{"?"},
		},
	}
	for _, c := range cases {
		got := redactSourceForLog(c.in)
		if got != c.wantHas {
			t.Errorf("redact(%q) = %q, want %q", c.in, got, c.wantHas)
		}
		for _, bad := range c.wantNotIn {
			if strings.Contains(got, bad) {
				t.Errorf("redact(%q) = %q still contains %q", c.in, got, bad)
			}
		}
	}
}

func TestRedactSourceForLog_TruncatesSearchQuery(t *testing.T) {
	long := "some very long potentially sensitive search query that should not be logged verbatim"
	got := redactSourceForLog(long)
	if len(got) > 32 {
		t.Errorf("search query not truncated: %q (len %d)", got, len(got))
	}
}
