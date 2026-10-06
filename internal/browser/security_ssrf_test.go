package browser

import "testing"

func TestClassifyNavigateHost(t *testing.T) {
	cases := []struct {
		url      string
		internal bool
	}{
		{"http://169.254.169.254/latest/meta-data/", true},
		{"http://metadata.google.internal/", true},
		{"http://localhost:8080/app", true},
		{"http://127.0.0.1/", true},
		{"http://10.0.0.5/", true},
		{"http://192.168.1.10/", true},
		{"http://172.16.0.1/", true},
		{"http://[::1]/", true},
		{"http://0.0.0.0/", true},
		{"https://example.com/", false},
		{"https://8.8.8.8/", false},
		{"not a url", false},
		{"", false},
	}
	for _, c := range cases {
		got, reason := ClassifyNavigateHost(c.url)
		if got != c.internal {
			t.Errorf("ClassifyNavigateHost(%q) = %v (%q), want internal=%v", c.url, got, reason, c.internal)
		}
		if got && reason == "" {
			t.Errorf("ClassifyNavigateHost(%q) internal but empty reason", c.url)
		}
	}
}
