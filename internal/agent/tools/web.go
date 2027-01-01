package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/netguard"
	"roboticus/internal/textutil"
)

// WebSearchTool performs web searches using a configurable search API.
type WebSearchTool struct {
	httpClient *http.Client
	searchURL  string
	apiKey     string
}

// NewWebSearchTool creates a web search tool. Its client applies http_fetch's SSRF policy
// (netguard.PublicIPForHost) at the boundary that matters for web_search: REDIRECTS. The initial endpoint
// is operator-configured and trusted — including a local search gateway (e.g. SearxNG on
// localhost), which must keep working — and the model controls only the query param, never the
// host, so there is no model-driven initial-host SSRF. The real vector is a (malicious or
// compromised) search provider redirecting onto 169.254.169.254 / a private host; the redirect
// guard refuses that escalation and bounds redirect chains. This closes the #41 parity gap
// without parenting the operator's own configured endpoint.
func NewWebSearchTool(searchURL, apiKey string) *WebSearchTool {
	trimmed := strings.TrimSpace(searchURL)
	trustedHost := ""
	if u, err := url.Parse(trimmed); err == nil {
		trustedHost = u.Hostname() // the operator-configured endpoint is trusted (may be a local gateway)
	}
	return &WebSearchTool{
		httpClient: newRedirectGuardedClient(15*time.Second, trustedHost, net.DefaultResolver),
		searchURL:  trimmed,
		apiKey:     apiKey,
	}
}

func (t *WebSearchTool) Name() string        { return "web_search" }
func (t *WebSearchTool) Description() string { return "Search the web for current information." }
func (t *WebSearchTool) Risk() RiskLevel     { return RiskCaution }
func (t *WebSearchTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"query": {"type": "string", "description": "The search query"},
			"num_results": {"type": "integer", "description": "Number of results to return (default 5, max 10)"}
		},
		"required": ["query"]
	}`)
}

func (t *WebSearchTool) Execute(ctx context.Context, params string, _ *Context) (*Result, error) {
	var p struct {
		Query      string `json:"query"`
		NumResults int    `json:"num_results"`
	}
	if err := json.Unmarshal([]byte(params), &p); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	if p.Query == "" {
		return nil, fmt.Errorf("query is required")
	}
	if p.NumResults <= 0 || p.NumResults > 10 {
		p.NumResults = 5
	}

	u, err := url.Parse(t.searchURL)
	if err != nil {
		return nil, fmt.Errorf("invalid search URL: %w", err)
	}
	if !isConfiguredSearchAPIURL(u) {
		return nil, fmt.Errorf("search URL must be a configured JSON search API or gateway")
	}
	q := u.Query()
	q.Set("q", p.Query)
	q.Set("format", "json")
	q.Set("count", fmt.Sprintf("%d", p.NumResults))
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if err != nil {
		return nil, err
	}
	if t.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+t.apiKey)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Roboticus/1.0 (+https://kopos.ai)")

	resp, err := t.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("search request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return nil, fmt.Errorf("reading search response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("search API returned %d: %s", resp.StatusCode, string(body))
	}
	if looksLikeSearchProviderChallenge(body) {
		return nil, fmt.Errorf("search provider challenge returned instead of search results")
	}

	var result struct {
		Results []struct {
			Title   string `json:"title"`
			URL     string `json:"url"`
			Content string `json:"content"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("search API returned non-JSON response: %w", err)
	}

	var sb strings.Builder
	for i, r := range result.Results {
		if i >= p.NumResults {
			break
		}
		fmt.Fprintf(&sb, "%d. %s\n   %s\n   %s\n\n", i+1, r.Title, r.URL, r.Content)
	}

	if sb.Len() == 0 {
		return &Result{Output: "No results found."}, nil
	}
	return &Result{Output: sb.String()}, nil
}

func isConfiguredSearchAPIURL(u *url.URL) bool {
	if u == nil || u.Scheme == "" || u.Host == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	path := strings.ToLower(u.EscapedPath())
	if strings.Contains(host, "duckduckgo.com") && host != "api.duckduckgo.com" {
		return false
	}
	if (host == "google.com" || strings.HasSuffix(host, ".google.com")) && host != "www.googleapis.com" {
		return false
	}
	if strings.Contains(path, "/html") {
		return false
	}
	return true
}

func looksLikeSearchProviderChallenge(body []byte) bool {
	text := strings.ToLower(string(body))
	return strings.Contains(text, "bots use duckduckgo too") ||
		strings.Contains(text, "captcha challenge") ||
		strings.Contains(text, "captcha") && strings.Contains(text, "duckduckgo")
}

// HTTPFetchTool fetches content from a URL.
type HTTPFetchTool struct {
	httpClient       *http.Client
	resolver         netguard.Resolver
	maxDownloadBytes int
}

// NewHTTPFetchTool creates an HTTP fetch tool with the default download cap.
func NewHTTPFetchTool() *HTTPFetchTool {
	return NewHTTPFetchToolWithMaxBytes(core.DefaultWebMaxFetchDownloadBytes)
}

// NewHTTPFetchToolWithMaxBytes creates an HTTP fetch tool bounded to maxBytes
// (non-positive falls back to core.DefaultWebMaxFetchDownloadBytes).
func NewHTTPFetchToolWithMaxBytes(maxBytes int) *HTTPFetchTool {
	if maxBytes <= 0 {
		maxBytes = core.DefaultWebMaxFetchDownloadBytes
	}
	return &HTTPFetchTool{
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 5 {
					return fmt.Errorf("too many redirects")
				}
				return nil
			},
		},
		resolver:         net.DefaultResolver,
		maxDownloadBytes: maxBytes,
	}
}

func (t *HTTPFetchTool) Name() string { return toolNameHTTPFetch }

// maxFetchDownloadBytes bounds what http_fetch downloads (bandwidth and memory). It is not the
// context budget: the model-facing token budget is applied centrally, per result, by the agent loop.
const maxFetchDownloadBytes = core.DefaultWebMaxFetchDownloadBytes

func (t *HTTPFetchTool) Description() string { return "Fetch content from a URL via HTTP GET." }
func (t *HTTPFetchTool) Risk() RiskLevel     { return RiskCaution }
func (t *HTTPFetchTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"url": {"type": "string", "description": "The URL to fetch"},
			"headers": {"type": "object", "description": "Optional HTTP headers"}
		},
		"required": ["url"]
	}`)
}

func (t *HTTPFetchTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	var p struct {
		URL     string            `json:"url"`
		Headers map[string]string `json:"headers"`
	}
	if err := json.Unmarshal([]byte(params), &p); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	if p.URL == "" {
		return nil, fmt.Errorf("url is required")
	}

	parsed, err := url.Parse(p.URL)
	if err != nil {
		return nil, fmt.Errorf("invalid URL: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, fmt.Errorf("only http and https URLs are supported")
	}

	resolver := t.resolver
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	if _, err := netguard.PublicIPForHost(ctx, resolver, parsed.Hostname()); err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, "GET", p.URL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Roboticus/1.0")
	for k, v := range p.Headers {
		req.Header.Set(k, v)
	}

	resp, err := t.httpClientForFetch(resolver).Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	limit := int64(t.maxDownloadBytes)
	if limit <= 0 {
		limit = maxFetchDownloadBytes
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, fmt.Errorf("reading response: %w", err)
	}

	// Hand the model text, not markup (KOP-177). HTMLToText reports false for non-HTML, which
	// passes through unchanged.
	bodyText := string(body)
	if text, isHTML := textutil.HTMLToText(bodyText); isHTML {
		bodyText = text
	}

	// Emit only grounding (URL + HTTP status) and the body — never raw transport
	// headers, which a model fed them will template into its cited answer
	// (ADV-WEB-TRANSPORT-LEAK). SanitizeWebReadOutput is the enforced invariant
	// for every web-read tool; applied here as defense-in-depth too.
	output := fmt.Sprintf("Source URL: %s\nHTTP %d %s\n\n%s",
		resp.Request.URL.String(),
		resp.StatusCode, resp.Status,
		bodyText,
	)
	return &Result{Output: SanitizeWebReadOutput(output)}, nil
}

func (t *HTTPFetchTool) httpClientForFetch(resolver netguard.Resolver) *http.Client {
	base := t.httpClient
	if base == nil {
		base = NewHTTPFetchTool().httpClient
	}
	transport, ok := base.Transport.(*http.Transport)
	if base.Transport != nil && !ok {
		return base
	}
	cloned := *base
	if transport == nil {
		transport = http.DefaultTransport.(*http.Transport)
	}
	pinnedTransport := transport.Clone()
	pinnedTransport.Proxy = nil
	dialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	pinnedTransport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, fmt.Errorf("invalid dial target: %w", err)
		}
		ip, err := netguard.PublicIPForHost(ctx, resolver, host)
		if err != nil {
			return nil, err
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
	}
	cloned.Transport = pinnedTransport
	return &cloned
}

// newRedirectGuardedClient returns an *http.Client that trusts the initial (operator-configured)
// request host but refuses a REDIRECT onto a private/reserved/metadata address, and bounds
// redirect chains to 5. It reuses http_fetch's SSRF policy (netguard.PublicIPForHost —
// single source) at web_search's real trust boundary: the initial endpoint is trusted (a local
// search gateway must keep working), while a search provider redirecting us to 169.254.169.254 or
// a private host is the actual SSRF escalation and is blocked. resolver is package-injectable for
// deterministic tests.
func newRedirectGuardedClient(timeout time.Duration, trustedHost string, resolver netguard.Resolver) *http.Client {
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil // a proxy could bypass the IP pin
	dialer := &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, fmt.Errorf("invalid dial target: %w", err)
		}
		// The operator-configured endpoint is trusted (it may legitimately be a local gateway) and
		// is dialed as-is. ANY OTHER host is a redirect target: resolve + validate it to a public IP
		// and PIN that IP for the dial, so a private/reserved/metadata redirect is refused and a
		// DNS-rebind between the check and the dial cannot slip a second, private resolution through
		// (the gap http_fetch already closes with its pinned dialer).
		if trustedHost != "" && strings.EqualFold(host, trustedHost) {
			return dialer.DialContext(ctx, network, address)
		}
		ip, err := netguard.PublicIPForHost(ctx, resolver, host)
		if err != nil {
			return nil, fmt.Errorf("search redirect blocked: %w", err)
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(_ *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return fmt.Errorf("too many redirects")
			}
			return nil
		},
	}
}

// privateHostResolver is the DNS resolver isPrivateHost uses for its SSRF
// pre-flight check. It is a package var so tests can inject a deterministic
// resolver — a unit test must not depend on live DNS. (An unresolvable host on
// a restricted CI runner made gholaValidateTargetURL hang the full lookup
// timeout and flake the macOS race job.)
var privateHostResolver netguard.Resolver = net.DefaultResolver

// isPrivateHost is fail-closed: a lookup failure counts as private. netguard.PublicIPForHost
// bounds the lookup, so a slow resolver cannot hang the caller.
func isPrivateHost(host string) bool {
	_, err := netguard.PublicIPForHost(context.Background(), privateHostResolver, host)
	return err != nil
}
