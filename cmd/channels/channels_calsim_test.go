package channels

import (
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
)

// calSimFixture seeds one event, so a test can prove the printed url reaches it.
const calSimFixture = `
[[event]]
uid = "standup"
summary = "Daily standup"
start = 2026-03-02T09:00:00Z
end = 2026-03-02T09:15:00Z
organizer = "zack@example.com"
attendees = ["zack@example.com"]
`

// calSimConfig mirrors the part of the engine config the block fills. The test
// declares its own type rather than importing core.Config, because what is
// asserted is that the printed text parses as TOML under the keys the engine
// reads, and a struct that shared the engine's would hide a key that moved.
type calSimConfig struct {
	Channels struct {
		Calendar struct {
			Enabled   bool   `toml:"enabled"`
			CalDAVURL string `toml:"caldav_url"`
			Username  string `toml:"username"`
		} `toml:"calendar"`
	} `toml:"channels"`
}

func calSimFixtureFile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "calendar.toml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("writing the fixture: %v", err)
	}
	return path
}

func parseCalSimBlock(t *testing.T, block string) calSimConfig {
	t.Helper()
	var cfg calSimConfig
	if err := toml.Unmarshal([]byte(block), &cfg); err != nil {
		t.Fatalf("the printed block does not parse as TOML: %v\n%s", err, block)
	}
	return cfg
}

// TestCalSimConfigBlockCarriesTheBoundPort pins the "done when": the command
// runs with port 0 and the block names the port the listener took.
//
// An ephemeral port is only known after the bind, so a block built from the
// flag would print 0 and the paste would reach nothing.
func TestCalSimConfigBlockCarriesTheBoundPort(t *testing.T) {
	srv, block, err := startCalSim(calSimRunOptions{fixture: calSimFixtureFile(t, calSimFixture), port: 0})
	if err != nil {
		t.Fatalf("starting the simulator: %v", err)
	}
	defer func() { _ = srv.Close() }()

	cfg := parseCalSimBlock(t, block)
	if !cfg.Channels.Calendar.Enabled {
		t.Error("the block leaves the calendar channel off")
	}

	parsed, err := url.Parse(cfg.Channels.Calendar.CalDAVURL)
	if err != nil {
		t.Fatalf("the printed caldav_url is not a url: %v", err)
	}
	if parsed.Port() != strconv.Itoa(srv.Port()) {
		t.Errorf("the block names port %q, want the bound port %d", parsed.Port(), srv.Port())
	}
	if parsed.Port() == "0" {
		t.Error("the block names the port that was asked for, not the port that was bound")
	}
}

// TestCalSimPrintedURLReachesTheSeededCollection pins the second "done when".
//
// The port alone does not prove the paste works: a url that named the right
// port and the wrong collection path would answer 404 for every resource the
// fixture seeded. The test reads a seeded resource through the printed url.
func TestCalSimPrintedURLReachesTheSeededCollection(t *testing.T) {
	srv, block, err := startCalSim(calSimRunOptions{fixture: calSimFixtureFile(t, calSimFixture), port: 0})
	if err != nil {
		t.Fatalf("starting the simulator: %v", err)
	}
	defer func() { _ = srv.Close() }()

	base := parseCalSimBlock(t, block).Channels.Calendar.CalDAVURL
	resp, err := http.Get(base + "standup.ics")
	if err != nil {
		t.Fatalf("reading the seeded resource: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the printed url answers %d for a seeded resource, want 200", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading the body: %v", err)
	}
	if !strings.Contains(string(body), "UID:standup") {
		t.Errorf("the resource read back is not the fixture event:\n%s", body)
	}
}

// TestCalSimWithoutAFixtureStartsEmpty pins that the fixture flag is optional.
//
// The command is also the way to start a calendar the engine writes to first,
// so an absent fixture starts an empty collection rather than failing. The
// block says so, because an empty collection answers 404 for every read and an
// operator would otherwise read that as a broken simulator.
func TestCalSimWithoutAFixtureStartsEmpty(t *testing.T) {
	srv, block, err := startCalSim(calSimRunOptions{port: 0})
	if err != nil {
		t.Fatalf("starting the simulator: %v", err)
	}
	defer func() { _ = srv.Close() }()

	if cfg := parseCalSimBlock(t, block); cfg.Channels.Calendar.Username == "" {
		t.Error("the block names no username")
	}
	if !strings.Contains(block, "The collection is empty") {
		t.Errorf("the block does not say the collection is empty:\n%s", block)
	}
}
