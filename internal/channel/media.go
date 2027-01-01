package channel

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"

	"roboticus/internal/httpx"
	"roboticus/internal/netguard"
	"roboticus/internal/textutil"
)

const (
	defaultMaxFileSize = 10 * 1024 * 1024 // 10 MB
	defaultTimeout     = 30 * time.Second
	maxFilenameLen     = 255
)

// MediaService downloads remote media with SSRF protection.
type MediaService struct {
	maxFileSize int64
	httpClient  *http.Client
	validateURL func(string) error // override for testing; nil means use ValidateRemoteURL
}

// DownloadedMedia holds a fetched file's bytes and metadata.
type DownloadedMedia struct {
	Data        []byte
	ContentType string
	Filename    string
	SizeBytes   int64
}

// NewMediaService creates a MediaService with sensible defaults.
func NewMediaService() *MediaService {
	return &MediaService{
		maxFileSize: defaultMaxFileSize,
		httpClient:  httpx.GuardedHTTPClient(defaultTimeout),
	}
}

// NewMediaServiceWithOptions creates a MediaService with custom limits.
func NewMediaServiceWithOptions(maxFileSize int64, timeout time.Duration) *MediaService {
	return &MediaService{
		maxFileSize: maxFileSize,
		httpClient:  httpx.GuardedHTTPClient(timeout),
	}
}

// ValidateRemoteURL checks that rawURL is safe to fetch (not an internal/private address).
func ValidateRemoteURL(rawURL string) error {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("invalid URL: %w", err)
	}

	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("unsupported scheme %q: only http and https are allowed", parsed.Scheme)
	}

	host := parsed.Hostname()
	if host == "" {
		return fmt.Errorf("URL has no host")
	}

	// Same guard as the dial-time check in the client, so the pre-flight answer and the
	// connection policy cannot drift apart (IPv6 ULA, IPv4-mapped, link-local, metadata, mDNS).
	if _, err := netguard.PublicIPForHost(context.Background(), nil, host); err != nil {
		return fmt.Errorf("host %q is not allowed: %w", host, err)
	}
	return nil
}

// Download fetches media from rawURL with SSRF protection and size limits.
func (m *MediaService) Download(ctx context.Context, rawURL string) (*DownloadedMedia, error) {
	validate := ValidateRemoteURL
	if m.validateURL != nil {
		validate = m.validateURL
	}
	if err := validate(rawURL); err != nil {
		return nil, fmt.Errorf("URL validation failed: %w", err)
	}

	// HEAD to check Content-Length before downloading.
	headReq, err := http.NewRequestWithContext(ctx, http.MethodHead, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("creating HEAD request: %w", err)
	}
	headResp, err := m.httpClient.Do(headReq)
	if err != nil {
		return nil, fmt.Errorf("HEAD request failed: %w", err)
	}
	_ = headResp.Body.Close()

	if headResp.ContentLength > m.maxFileSize {
		return nil, fmt.Errorf("file too large: Content-Length %d exceeds limit %d", headResp.ContentLength, m.maxFileSize)
	}

	// GET to download the body.
	getReq, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("creating GET request: %w", err)
	}
	getResp, err := m.httpClient.Do(getReq)
	if err != nil {
		return nil, fmt.Errorf("GET request failed: %w", err)
	}
	defer func() { _ = getResp.Body.Close() }()

	// Read up to maxFileSize+1 to detect truncation.
	data, err := io.ReadAll(io.LimitReader(getResp.Body, m.maxFileSize+1))
	if err != nil {
		return nil, fmt.Errorf("reading response body: %w", err)
	}
	if int64(len(data)) > m.maxFileSize {
		return nil, fmt.Errorf("file too large: body exceeds limit %d", m.maxFileSize)
	}

	contentType := getResp.Header.Get("Content-Type")
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	parsed, _ := url.Parse(rawURL)
	filename := SanitizeFilename(path.Base(parsed.Path))

	return &DownloadedMedia{
		Data:        data,
		ContentType: contentType,
		Filename:    filename,
		SizeBytes:   int64(len(data)),
	}, nil
}

const whatsAppGraphBaseURL = "https://graph.facebook.com/v18.0"

// DownloadWhatsAppMedia performs the WhatsApp Cloud API 2-step media download:
// Step 1: GET the media metadata to obtain the download URL.
// Step 2: GET the download URL to fetch the binary content.
// SSRF validation is applied to the returned download URL, and size limits are enforced.
func (m *MediaService) DownloadWhatsAppMedia(ctx context.Context, mediaID, accessToken string) (*DownloadedMedia, error) {
	if mediaID == "" {
		return nil, fmt.Errorf("whatsapp media: empty media ID")
	}
	if accessToken == "" {
		return nil, fmt.Errorf("whatsapp media: empty access token")
	}

	// Step 1: Get media metadata to find download URL.
	metaURL := whatsAppGraphBaseURL + "/" + mediaID
	metaReq, err := http.NewRequestWithContext(ctx, http.MethodGet, metaURL, nil)
	if err != nil {
		return nil, fmt.Errorf("whatsapp media meta request: %w", err)
	}
	metaReq.Header.Set("Authorization", "Bearer "+accessToken)

	metaResp, err := m.httpClient.Do(metaReq)
	if err != nil {
		return nil, fmt.Errorf("whatsapp media meta fetch: %w", err)
	}
	defer func() { _ = metaResp.Body.Close() }()

	if metaResp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(metaResp.Body)
		return nil, fmt.Errorf("whatsapp media meta %d: %s", metaResp.StatusCode, string(body))
	}

	var meta struct {
		URL      string `json:"url"`
		MimeType string `json:"mime_type"`
		FileSize int64  `json:"file_size"`
	}
	if err := json.NewDecoder(metaResp.Body).Decode(&meta); err != nil {
		return nil, fmt.Errorf("whatsapp media meta decode: %w", err)
	}

	if meta.URL == "" {
		return nil, fmt.Errorf("whatsapp media: no download URL in metadata")
	}

	// SSRF validation on the returned download URL.
	validate := ValidateRemoteURL
	if m.validateURL != nil {
		validate = m.validateURL
	}
	if err := validate(meta.URL); err != nil {
		return nil, fmt.Errorf("whatsapp media URL validation failed: %w", err)
	}

	// Check declared size against limit.
	if meta.FileSize > 0 && meta.FileSize > m.maxFileSize {
		return nil, fmt.Errorf("whatsapp media too large: declared %d exceeds limit %d", meta.FileSize, m.maxFileSize)
	}

	// Step 2: Download the binary content.
	dlReq, err := http.NewRequestWithContext(ctx, http.MethodGet, meta.URL, nil)
	if err != nil {
		return nil, fmt.Errorf("whatsapp media download request: %w", err)
	}
	dlReq.Header.Set("Authorization", "Bearer "+accessToken)

	dlResp, err := m.httpClient.Do(dlReq)
	if err != nil {
		return nil, fmt.Errorf("whatsapp media download: %w", err)
	}
	defer func() { _ = dlResp.Body.Close() }()

	if dlResp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(dlResp.Body)
		return nil, fmt.Errorf("whatsapp media download %d: %s", dlResp.StatusCode, string(body))
	}

	data, err := io.ReadAll(io.LimitReader(dlResp.Body, m.maxFileSize+1))
	if err != nil {
		return nil, fmt.Errorf("whatsapp media read body: %w", err)
	}
	if int64(len(data)) > m.maxFileSize {
		return nil, fmt.Errorf("whatsapp media too large: body exceeds limit %d", m.maxFileSize)
	}

	contentType := meta.MimeType
	if contentType == "" {
		contentType = dlResp.Header.Get("Content-Type")
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	return &DownloadedMedia{
		Data:        data,
		ContentType: contentType,
		Filename:    SanitizeFilename(mediaID),
		SizeBytes:   int64(len(data)),
	}, nil
}

var safeFilenameRe = regexp.MustCompile(`[^a-zA-Z0-9._-]`)

// SanitizeFilename strips directory components, replaces unsafe characters, and limits length.
func SanitizeFilename(name string) string {
	// Strip directory traversal and path components.
	name = path.Base(name)
	// Replace backslash-separated components too.
	if idx := strings.LastIndex(name, `\`); idx >= 0 {
		name = name[idx+1:]
	}

	// Replace unsafe characters.
	name = safeFilenameRe.ReplaceAllString(name, "_")

	// Trim leading/trailing underscores and dots for cleanliness.
	name = strings.Trim(name, "_.")

	if name == "" {
		return "download"
	}

	if len(name) > maxFilenameLen {
		name = textutil.TruncateBytes(name, maxFilenameLen)
	}

	return name
}
