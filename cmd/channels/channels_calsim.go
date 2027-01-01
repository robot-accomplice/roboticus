// Code organization: part of package channels, split from channels.go (~500-line cap).
package channels

import (
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"roboticus/internal/calsim"

	"github.com/spf13/cobra"
)

// calSimCollection is the calendar collection the simulator serves. The path is
// fixed rather than a flag: the fixture names events, not collections, and a
// second knob would only let the printed config and the seeded store disagree.
const calSimCollection = "/calendars/assistant/default/"

type calSimRunOptions struct {
	fixture string
	port    int
}

var calSimOptions calSimRunOptions

var channelsCalSimCmd = &cobra.Command{
	Use:   "cal-sim",
	Short: "Run a local fake CalDAV server for calendar channel testing",
	Long: `Run a local fake CalDAV server.

The server answers only what the engine's own calendar client sends. It holds no
certificate and speaks plain HTTP, and it checks no credential: every request is
served. The command prints the config block to paste, with the port it bound.

Use it to exercise the calendar channel without a real calendar account. It is a
test tool and it has no authentication: do not expose it outside the local
machine.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runCalSim(calSimOptions)
	},
}

func runCalSim(opts calSimRunOptions) error {
	srv, block, err := startCalSim(opts)
	if err != nil {
		return err
	}
	defer func() { _ = srv.Close() }()

	fmt.Print(block)
	fmt.Fprintln(os.Stderr, "cal-sim is running. Press Ctrl-C to stop.")

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
	fmt.Fprintln(os.Stderr, "cal-sim stopped.")
	return nil
}

// startCalSim binds the server and builds the config block for it.
//
// The bind and the block are one step, because the block must name the port the
// listener took. A caller that built the block from the flag would print 0 in
// the default case, and the paste would reach nothing.
func startCalSim(opts calSimRunOptions) (*calsim.Server, string, error) {
	store, err := loadCalSimStore(opts.fixture)
	if err != nil {
		return nil, "", err
	}

	srv, err := calsim.ListenHTTP(store, opts.port)
	if err != nil {
		return nil, "", err
	}
	return srv, calSimConfigBlock(srv.CalendarURL(), len(store.List())), nil
}

func loadCalSimStore(fixture string) (*calsim.Store, error) {
	if strings.TrimSpace(fixture) == "" {
		return calsim.NewStore(calSimCollection), nil
	}
	return calsim.LoadFixture(fixture, calSimCollection)
}

// calSimConfigBlock is the config the engine needs to reach this server.
//
// It names no credential_ref. The simulator checks nothing, so there is no
// secret to hold, and the configured-access surface reports the credential as
// unverified. That report is correct: the engine has not proved an account here
// because there is no account to prove.
func calSimConfigBlock(calendarURL string, seeded int) string {
	var b strings.Builder
	b.WriteString("[channels.calendar]\n")
	b.WriteString("enabled = true\n")
	fmt.Fprintf(&b, "caldav_url = %q\n", calendarURL)
	b.WriteString("username = \"simulator\"\n")
	b.WriteString("# The simulator checks no credential, so no password is needed.\n")
	if seeded == 0 {
		b.WriteString("# The collection is empty. Seed it with --fixture, or let the engine write to it.\n")
	}
	return b.String()
}

func init() {
	channelsCalSimCmd.Flags().StringVar(&calSimOptions.fixture, "fixture", "", "TOML file that seeds the calendar collection")
	channelsCalSimCmd.Flags().IntVar(&calSimOptions.port, "port", 0, "port to bind, 0 selects a free port")
	channelsCmd.AddCommand(channelsCalSimCmd)
}
