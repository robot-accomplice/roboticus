package tools

import (
	"strings"
	"testing"
)

// TestSanitizeWebReadOutput pins the single web-read sanitizer invariant: raw
// transport headers are stripped from both web-read output shapes (http_fetch's
// templated Content-Type/Content-Length lines and ghola's raw -i header block)
// while the URL/status grounding and the response body are preserved — including
// body lines that read like "Label: value" source content.
func TestSanitizeWebReadOutput(t *testing.T) {
	cases := []struct {
		name        string
		in          string
		mustHave    []string
		mustNotHave []string
	}{
		{
			name:        "http_fetch shape strips content headers, keeps grounding+body",
			in:          "Source URL: https://api.coingecko.com/price\nHTTP 200 200 OK\nContent-Type: application/json; charset=utf-8\nContent-Length: 28\n\n{\"ethereum\":{\"usd\":1823.74}}",
			mustHave:    []string{"Source URL: https://api.coingecko.com/price", "HTTP 200 200 OK", `{"ethereum":{"usd":1823.74}}`},
			mustNotHave: []string{"Content-Type:", "Content-Length:"},
		},
		{
			name:        "ghola raw block strips full header block, keeps body",
			in:          "HTTP/1.1 200 OK\nServer: cloudflare\nContent-Type: application/json\nAccess-Control-Allow-Origin: *\nStrict-Transport-Security: max-age=600\n\n{\"price\":1823.74}",
			mustHave:    []string{`{"price":1823.74}`},
			mustNotHave: []string{"Content-Type:", "Server:", "Access-Control-Allow-Origin:", "Strict-Transport-Security:"},
		},
		{
			name:        "body Label: value source content is preserved",
			in:          "Source URL: https://example.com/article\nHTTP 200 200 OK\nContent-Type: text/html\n\nPrice: $1,823.74\nUpdated: 2026-06-15",
			mustHave:    []string{"Price: $1,823.74", "Updated: 2026-06-15"},
			mustNotHave: []string{"Content-Type:"},
		},
		{
			name:        "redirect chain: multiple header blocks stripped",
			in:          "HTTP/1.1 301 Moved Permanently\nLocation: https://x/y\n\nHTTP/1.1 200 OK\nContent-Type: text/plain\n\nfinal body",
			mustHave:    []string{"final body"},
			mustNotHave: []string{"Location:", "Content-Type:", "301", "Moved"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := SanitizeWebReadOutput(tc.in)
			for _, want := range tc.mustHave {
				if !strings.Contains(got, want) {
					t.Errorf("sanitized output dropped %q:\n%s", want, got)
				}
			}
			for _, bad := range tc.mustNotHave {
				if strings.Contains(got, bad) {
					t.Errorf("sanitized output leaked transport metadata %q:\n%s", bad, got)
				}
			}
		})
	}
}
