package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/spf13/viper"

	"roboticus/cmd/internal/cmdutil"
)

// defaultDaemonBaseURL is the loopback gateway the daemon serves on when --url
// (gateway.url) is unset.
const defaultDaemonBaseURL = "http://127.0.0.1:18789"

// resolveSessions returns the session list, querying the DAEMON's /api/sessions first
// (#13). The old `sessions list` read the local state.db DIRECTLY: it ignored --url (a
// dead target still returned local data), diverged from the dashboard's count, and — most
// importantly — could return an empty result during a daemon restart and exit 0, silently
// passing "couldn't read" off as "no sessions" (a fail-loud violation). Routing through the
// daemon honors --url, matches the dashboard, and turns a down daemon into a LOUD signal:
// if --url was explicitly targeted we error rather than silently read a different (local)
// source; otherwise we fall back to the local DB with an explicit notice.
func resolveSessions(ctx context.Context, limit int) (map[string]any, error) {
	urlFlag := strings.TrimSpace(viper.GetString("gateway.url"))
	base := urlFlag
	if base == "" {
		base = defaultDaemonBaseURL
	}
	data, err := fetchSessionsFromDaemon(ctx, base, limit, cmdutil.DaemonAPIKey())
	if err == nil {
		return data, nil
	}
	if errors.Is(err, errDaemonRefused) {
		// The daemon is up and refused us. The local database is not a substitute view.
		return nil, fmt.Errorf("daemon at %s: %w", base, err)
	}
	if urlFlag != "" {
		return nil, fmt.Errorf("could not reach the daemon at %s: %w (it may be down; not falling back to the local database, which would show a different source than the one you targeted)", base, err)
	}
	cmdutil.OutputMessage("(the daemon is not reachable; reading sessions from the local database directly, which may differ from a running daemon's view)")
	return readLocalSessions(ctx, limit)
}

// errDaemonRefused means the daemon answered HTTP 401 or 403: it runs and refused this key.
var errDaemonRefused = errors.New("daemon refused the request (set --api-key or ROBOTICUS_API_KEY to server.api_key)")

func fetchSessionsFromDaemon(ctx context.Context, base string, limit int, apiKey string) (map[string]any, error) {
	url := fmt.Sprintf("%s/api/sessions?limit=%d", strings.TrimRight(base, "/"), limit)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if apiKey != "" {
		req.Header.Set("X-Api-Key", apiKey)
	}
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, fmt.Errorf("HTTP %d: %w", resp.StatusCode, errDaemonRefused)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("daemon returned HTTP %d", resp.StatusCode)
	}
	var data map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return nil, fmt.Errorf("decoding sessions response: %w", err)
	}
	return data, nil
}
