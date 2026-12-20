package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/fzakaria/nixlore/internal/spool"
	"github.com/fzakaria/nixlore/internal/watch"
)

// defaultGateway is where a machine at exe.dev posts a mail for its
// owner. The address is link-local: it only exists on such a machine.
const defaultGateway = "http://169.254.169.254/gateway/email/send"

// addresses is a flag that may be given several times.
type addresses []string

// String writes the addresses the flag holds, for the flag's usage.
func (a *addresses) String() string {
	return strings.Join(*a, " ")
}

// Set adds one address.
func (a *addresses) Set(value string) error {
	*a = append(*a, value)
	return nil
}

// runWatch is "nixlore watch": one look at the archive, and a mail to its
// owner if what is wrong has changed.
func runWatch(args []string) error {
	flags := flag.NewFlagSet("watch", flag.ExitOnError)
	spoolDir := flags.String("spool", defaultSpool, "directory the fetched threads are kept in")
	mirrored := flags.String("mirrored", "", "directory with a file per mirrored part (default: no mirror to watch)")
	state := flags.String("state", "watch.json", "file the last report is remembered in")
	to := flags.String("to", "", "address the mails go to")
	gateway := flags.String("gateway", defaultGateway, "address a mail is posted to as JSON, with the fields to, subject and body")
	name := flags.String("name", defaultDomain, "name of the archive in the subject of a mail")
	var probes addresses
	flags.Var(&probes, "probe", "address that must answer 200; may be given several times")
	flags.Usage = func() {
		fmt.Fprintf(flags.Output(), `usage: nixlore watch -to <address> [flags]

Looks at the archive once: whether the sync is under %s behind, whether
the last push to the mirror is under %s old, and whether every -probe
answers. Mails -to about a problem the owner was not told of yet, again
every %s while the same is wrong, and when all has been well for %s.
Meant to run from a timer.

`, watch.SyncPatience, watch.MirrorPatience, watch.RemindEvery, watch.CalmFor)
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *to == "" {
		return errors.New("-to is not set: nobody to mail")
	}

	store, err := spool.Open(*spoolDir)
	if err != nil {
		return err
	}
	watcher := watch.Watcher{
		Spool:   store,
		Marks:   *mirrored,
		Probes:  probes,
		State:   *state,
		Gateway: *gateway,
		To:      *to,
		Name:    *name,
		Logf: func(format string, args ...any) {
			fmt.Fprintf(os.Stderr, format+"\n", args...)
		},
	}
	return watcher.Run(context.Background())
}
