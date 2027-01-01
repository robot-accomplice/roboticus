package update

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// Source is one place to fetch a release asset from, with optional headers.
type Source struct {
	URL     string
	Header  http.Header
	Display string
}

// HTTPError is a non-200 download response.
type HTTPError struct {
	URL        string
	StatusCode int
	Status     string
}

func (e HTTPError) Error() string {
	return fmt.Sprintf("download %s returned %s", e.URL, e.Status)
}

// IsTransient reports whether err is a retryable HTTP download failure
// (429 / 5xx). Non-HTTP errors are treated as non-transient.
func IsTransient(err error) bool {
	var httpErr HTTPError
	if !errors.As(err, &httpErr) {
		return false
	}
	switch httpErr.StatusCode {
	case http.StatusTooManyRequests, http.StatusInternalServerError,
		http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

// Downloader fetches release assets to temp files, with transient-failure retry
// and ordered fallback sources. It is the testable core of the self-update
// download path; the CLI injects the HTTP client, retry schedule, and an
// optional progress/warn callback.
type Downloader struct {
	Client      *http.Client
	RetryDelays []time.Duration
	Warn        func(format string, a ...any)
}

func (d *Downloader) warn(format string, a ...any) {
	if d.Warn != nil {
		d.Warn(format, a...)
	}
}

// Download fetches a single URL into a temp file and returns its path.
func (d *Downloader) Download(ctx context.Context, url string) (string, error) {
	return d.FromSources(ctx, []Source{{URL: url, Display: url}})
}

// FromSources tries each source in order, returning the first success and
// warning before falling through to the next.
func (d *Downloader) FromSources(ctx context.Context, sources []Source) (string, error) {
	var errs []string
	for i, source := range sources {
		path, err := d.withRetry(ctx, source)
		if err == nil {
			return path, nil
		}
		errs = append(errs, err.Error())
		if i < len(sources)-1 {
			d.warn("Primary release asset download failed; trying fallback source...\n")
		}
	}
	return "", errors.New(strings.Join(errs, "; "))
}

func (d *Downloader) withRetry(ctx context.Context, source Source) (string, error) {
	var lastErr error
	for attempt := 0; attempt <= len(d.RetryDelays); attempt++ {
		path, err := d.once(ctx, source)
		if err == nil {
			return path, nil
		}
		lastErr = err
		if !IsTransient(err) || attempt >= len(d.RetryDelays) {
			break
		}
		delay := d.RetryDelays[attempt]
		d.warn("Transient download failure from %s: %v; retrying in %s...\n", source.Display, err, delay)
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return "", ctx.Err()
		case <-timer.C:
		}
	}
	return "", lastErr
}

func (d *Downloader) once(ctx context.Context, source Source) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, source.URL, nil)
	if err != nil {
		return "", err
	}
	for key, values := range source.Header {
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}
	resp, err := d.Client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", HTTPError{URL: source.Display, StatusCode: resp.StatusCode, Status: resp.Status}
	}

	tmp, err := os.CreateTemp("", "roboticus-update-*")
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(tmp, resp.Body); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return "", err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmp.Name())
		return "", err
	}
	return tmp.Name(), nil
}
