package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// WebSearchTool performs web searches using a configurable search API.
type WebSearchTool struct {
	httpClient *http.Client
	searchURL  string
	apiKey     string
}

// NewWebSearchTool creates a web search tool. Its client applies http_fetch's SSRF policy
// (publicIPForHost) at the boundary that matters for web_search: REDIRECTS. The initial endpoint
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
	req.Header.Set("User-Agent", "Roboticus/1.0 (+https://roboticus.ai)")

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
	httpClient *http.Client
	resolver   hostResolver
}

// NewHTTPFetchTool creates an HTTP fetch tool.
func NewHTTPFetchTool() *HTTPFetchTool {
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
		resolver: net.DefaultResolver,
	}
}

type hostResolver interface {
	LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error)
}

func (t *HTTPFetchTool) Name() string { return "http_fetch" }

// singleToolResultWindowShare caps ONE tool result at a fraction of the model's window, so a turn
// can hold several results plus system, catalog, grounding and an answer. charsPerToken mirrors
// llm.EstimateTokens' ratio, which is what the budget is counted in.
const (
	singleToolResultWindowShare   = 1 // numerator
	singleToolResultWindowDivisor = 4 // -> 25% of the window
	charsPerToken                 = 4
)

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
	if _, err := publicIPForHost(ctx, resolver, parsed.Hostname()); err != nil {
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

	// EXPERIMENT (#422): bound this result in the currency it SPENDS. 256KB is 65,536 tokens --
	// measured at 5.6x an entire 11,785-token budget on the shipping 3B, from one call. Cap a single
	// tool result at a fraction of the window so several can coexist; fall back to the old literal
	// when the window is unknown.
	maxFetchBytes := int64(256 * 1024)
	if tctx != nil && tctx.ContextWindowTokens > 0 {
		maxFetchBytes = int64(tctx.ContextWindowTokens) * singleToolResultWindowShare * charsPerToken / singleToolResultWindowDivisor
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxFetchBytes))
	if err != nil {
		return nil, fmt.Errorf("reading response: %w", err)
	}

	// Emit only grounding (URL + HTTP status) and the body — never raw transport
	// headers, which a model fed them will template into its cited answer
	// (ADV-WEB-TRANSPORT-LEAK). SanitizeWebReadOutput is the enforced invariant
	// for every web-read tool; applied here as defense-in-depth too.
	output := fmt.Sprintf("Source URL: %s\nHTTP %d %s\n\n%s",
		resp.Request.URL.String(),
		resp.StatusCode, resp.Status,
		string(body),
	)
	return &Result{Output: SanitizeWebReadOutput(output)}, nil
}

func (t *HTTPFetchTool) httpClientForFetch(resolver hostResolver) *http.Client {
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
		ip, err := publicIPForHost(ctx, resolver, host)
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
// redirect chains to 5. It reuses http_fetch's SSRF policy (publicIPForHost/isBlockedFetchIP —
// single source) at web_search's real trust boundary: the initial endpoint is trusted (a local
// search gateway must keep working), while a search provider redirecting us to 169.254.169.254 or
// a private host is the actual SSRF escalation and is blocked. resolver is package-injectable for
// deterministic tests.
func newRedirectGuardedClient(timeout time.Duration, trustedHost string, resolver hostResolver) *http.Client {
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
		ip, err := publicIPForHost(ctx, resolver, host)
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

func publicIPForHost(ctx context.Context, resolver hostResolver, host string) (net.IP, error) {
	lower := strings.ToLower(strings.TrimSpace(host))
	if lower == "" {
		return nil, fmt.Errorf("URL has no host")
	}
	if isPrivateHostString(lower) {
		return nil, fmt.Errorf("fetching from private or reserved addresses is not allowed")
	}
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	ips, err := resolver.LookupIPAddr(ctx, lower)
	if err != nil {
		return nil, fmt.Errorf("resolving host: %w", err)
	}
	var selected net.IP
	for _, ipAddr := range ips {
		ip := ipAddr.IP
		if ip == nil {
			continue
		}
		if isBlockedFetchIP(ip) {
			return nil, fmt.Errorf("fetching from private or reserved addresses is not allowed")
		}
		if selected == nil {
			selected = ip
		}
	}
	if selected == nil {
		return nil, fmt.Errorf("host resolved to no usable IP addresses")
	}
	return selected, nil
}

func isBlockedFetchIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	return ip.IsLoopback() ||
		ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified() ||
		ip.IsMulticast() ||
		ip.Equal(net.ParseIP("169.254.169.254"))
}

// privateHostResolver is the DNS resolver isPrivateHost uses for its SSRF
// pre-flight check. It is a package var so tests can inject a deterministic
// resolver — a unit test must not depend on live DNS. (An unresolvable host on
// a restricted CI runner made gholaValidateTargetURL hang the full lookup
// timeout and flake the macOS race job.)
var privateHostResolver hostResolver = net.DefaultResolver

// privateHostLookupTimeout bounds the SSRF pre-flight DNS lookup so a slow or
// unreachable resolver fails fast instead of hanging on the system default
// resolver timeout. On lookup failure isPrivateHost stays fail-closed (treats
// the host as private and blocks the fetch).
const privateHostLookupTimeout = 5 * time.Second

func isPrivateHost(host string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), privateHostLookupTimeout)
	defer cancel()
	_, err := publicIPForHost(ctx, privateHostResolver, host)
	return err != nil
}

// isPrivateHostString is a fallback string-based check when DNS resolution fails.
func isPrivateHostString(host string) bool {
	if host == "127.0.0.1" || host == "::1" || host == "0.0.0.0" || host == "localhost" {
		return true
	}
	if strings.HasPrefix(host, "10.") || strings.HasPrefix(host, "192.168.") || strings.HasPrefix(host, "169.254.") {
		return true
	}
	if strings.HasPrefix(host, "172.") {
		parts := strings.SplitN(host, ".", 3)
		if len(parts) >= 2 {
			second, err := strconv.Atoi(parts[1])
			if err == nil && second >= 16 && second <= 31 {
				return true
			}
		}
	}
	// IPv6 patterns.
	if strings.HasPrefix(host, "::ffff:") || strings.HasPrefix(host, "fe80:") || host == "::1" {
		return true
	}
	return false
}
