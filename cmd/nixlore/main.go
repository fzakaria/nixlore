// Command nixlore turns the issues and pull requests of a GitHub repository
// into the messages of a mailing list, for public-inbox to archive.
//
//	nixlore fetch     asks GitHub for threads and stores the answers in a spool
//	nixlore mail      converts spooled threads into a Maildir of messages
//	nixlore serve     serves pages about the threads, in front of public-inbox
//	nixlore sendmail  posts a mail reply to GitHub as a comment or review
//	nixlore watch     mails the owner when the archive stops keeping up
//
// Fetching and converting are separate so the archive can be converted
// again without fetching again, and so each can be run by hand on a few
// threads.
package main

import (
	"fmt"
	"os"
)

// version and build are set by the linker when Nix builds the command.
var (
	version = "dev"
	build   = ""
)

const (
	// exitFailure is the exit status of a command that failed.
	exitFailure = 1

	// exitUsage is the exit status of a command that was called wrongly.
	exitUsage = 2

	usage = `usage: nixlore <command> [flags] [thread numbers]

commands:
  fetch     fetch threads from GitHub into a spool
  mail      convert spooled threads into a Maildir
  catalog   bring the spool's catalog up to date, from the spool, and compact it
  serve     serve the pages of the archive, in front of public-inbox
  sendmail  post a mail reply to GitHub, as a mail client's sendmail
  watch     mail the owner when the sync, the mirror or the site is down
  version   print the version

Run "nixlore <command> -h" for the flags of a command.
`
)

// command is one subcommand: it gets the arguments after its name.
type command func(args []string) error

func main() {
	commands := map[string]command{
		"fetch":    runFetch,
		"mail":     runMail,
		"catalog":  runCatalog,
		"serve":    runServe,
		"sendmail": runSendmail,
		"watch":    runWatch,
		"version": func([]string) error {
			fmt.Println(version, build)
			return nil
		},
	}

	// The first argument names the command.
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(exitUsage)
	}
	run, ok := commands[os.Args[1]]
	if !ok {
		fmt.Fprintf(os.Stderr, "nixlore: unknown command %q\n\n%s", os.Args[1], usage)
		os.Exit(exitUsage)
	}
	if err := run(os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, "nixlore:", err)
		os.Exit(exitFailure)
	}
}
