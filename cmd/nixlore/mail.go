package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/fzakaria/nixlore/internal/github"
	"github.com/fzakaria/nixlore/internal/identity"
	"github.com/fzakaria/nixlore/internal/mail"
	"github.com/fzakaria/nixlore/internal/patch"
	"github.com/fzakaria/nixlore/internal/spool"
	"github.com/fzakaria/nixlore/internal/thread"
)

const (
	// defaultMaildir is where converted messages are delivered.
	defaultMaildir = "maildir"

	// defaultDomain is the host of the list. The domain is part of
	// every Message-ID, so changing it after an import orphans every
	// link to the archive.
	defaultDomain = "nixlore.dev"

	// threadBatch is how many threads are converted between fetches of
	// missing commits. One fetch of a few hundred pull request heads is
	// far cheaper than a few hundred fetches.
	threadBatch = 200

	// stdinArgument stands for "read thread numbers from stdin".
	stdinArgument = "-"

	// commentMarker starts a comment line in an opt-out file.
	commentMarker = "#"
)

// runMail is "nixlore mail": it converts threads of the spool into
// messages and delivers them to a Maildir.
func runMail(args []string) error {
	flags := flag.NewFlagSet("mail", flag.ExitOnError)
	spoolDir := flags.String("spool", defaultSpool, "directory the fetched threads are kept in")
	repositoryName := flags.String("repo", defaultRepository, "repository the threads are of, as owner/name")
	maildirDir := flags.String("maildir", defaultMaildir, "Maildir the messages are delivered to")
	domain := flags.String("domain", defaultDomain, "host of the list, which every Message-ID ends in")
	listName := flags.String("list", "", "name of the list (default: the repository's name)")
	gitDir := flags.String("git", "", "git repository that holds the commits of the pull requests")
	remote := flags.String("remote", "", "git remote or URL to fetch refs/pull/N/head from when a commit is missing")
	all := flags.Bool("all", false, "convert every thread in the spool")
	realAddresses := flags.Bool("real-addresses", false, "write from the address GitHub ties to a login, where the spool knows one")
	optOutFile := flags.String("opt-out", "", "file of logins, one per line, that always write from the noreply address")
	flags.Usage = func() {
		fmt.Fprint(flags.Output(), `usage: nixlore mail [flags] [thread numbers | -]

Converts the given threads, the threads whose numbers are read from stdin
when the argument is "-", or every thread of the spool with -all.

`)
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		return err
	}

	// Everything the command needs, checked before the first delivery.
	repo, err := parseRepository(*repositoryName)
	if err != nil {
		return err
	}
	store, err := spool.Open(*spoolDir)
	if err != nil {
		return err
	}
	numbers, err := mailNumbers(store, flags.Args(), *all)
	if err != nil {
		return err
	}
	maildir, err := mail.OpenMaildir(*maildirDir)
	if err != nil {
		return err
	}
	list := mail.List{Name: *listName, Domain: *domain}
	if list.Name == "" {
		list.Name = repo.Name
	}

	// Patches come from git when a repository is given. Without one,
	// every patch message says its commit is not available.
	source := mail.PatchSource(noPatches{})
	var repository *patch.Git
	if *gitDir != "" {
		repository = &patch.Git{Dir: *gitDir}
		source = repository
	}
	converter := mail.Converter{List: list, Patches: source}

	// Real addresses are opt-in for the operator and opt-out per login.
	if *realAddresses {
		book, err := identity.Load(store.Path(spool.IdentitiesFile))
		if err != nil {
			return err
		}
		optedOut, err := readOptOut(*optOutFile)
		if err != nil {
			return err
		}
		book.OptOut(optedOut)
		converter.Identities = book
	}

	// Convert and deliver the threads a batch at a time, so that the
	// missing commits of a whole batch arrive in one fetch.
	delivered := 0
	for batch := range slices.Chunk(numbers, threadBatch) {
		// Decode the batch.
		threads := make([]*thread.Thread, 0, len(batch))
		for _, number := range batch {
			raw, err := store.Get(number)
			if err != nil {
				return err
			}
			decoded, err := github.Decode(repo.Owner, repo.Name, raw)
			if err != nil {
				return fmt.Errorf("#%d: %w", number, err)
			}
			for _, connection := range decoded.Truncated {
				fmt.Fprintf(os.Stderr, "#%d: more %s than one page holds, the rest is left out\n", number, connection)
			}
			threads = append(threads, decoded)
		}

		// Fetch what git lacks. A fetch that fails is reported and not
		// fatal: the commits it would have brought get a message
		// without a patch.
		if repository != nil && *remote != "" {
			if err := repository.FetchPulls(*remote, missingPulls(repository, threads)); err != nil {
				fmt.Fprintln(os.Stderr, "fetch of pull request heads:", err)
			}

			// In a partial clone, one fetch brings the file contents
			// the patches of the whole batch need. Without it git
			// fetches them a commit at a time, which still works.
			if err := repository.Prefetch(*remote, commitsOf(threads)); err != nil {
				fmt.Fprintln(os.Stderr, "fetch of file contents:", err)
			}

			// Each of the two fetches left a pack file. A sync or a
			// backfill running beside this one may compact at the
			// same moment, and one of the two then fails harmlessly.
			if err := repository.Compact(patch.DefaultMaxPacks); err != nil {
				fmt.Fprintln(os.Stderr, "compacting the git repository:", err)
			}
		}

		// Convert and deliver.
		for _, decoded := range threads {
			messages, err := converter.Convert(decoded)
			if err != nil {
				return fmt.Errorf("#%d: %w", decoded.Number, err)
			}
			for _, message := range messages {
				if err := maildir.Deliver(message, list); err != nil {
					return err
				}
			}
			delivered += len(messages)
		}
	}
	fmt.Fprintf(os.Stderr, "delivered %d messages of %d threads to %s\n", delivered, len(numbers), *maildirDir)
	return nil
}

// noPatches is the PatchSource of a run without a git repository.
type noPatches struct{}

func (noPatches) Patch(oid string) (*patch.Patch, error) {
	return nil, fmt.Errorf("%s: %w", oid, patch.ErrMissing)
}

// mailNumbers works out which threads to convert from the arguments.
func mailNumbers(store *spool.Spool, args []string, all bool) ([]int, error) {
	if all {
		return store.Numbers()
	}
	if len(args) == 1 && args[0] == stdinArgument {
		return readNumbers()
	}
	if len(args) == 0 {
		return nil, errors.New("give thread numbers, - to read them from stdin, or -all")
	}
	return parseNumbers(args)
}

// readNumbers reads thread numbers from stdin, one per line, which is what
// "nixlore fetch" prints.
func readNumbers() ([]int, error) {
	var lines []string
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		lines = append(lines, line)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return parseNumbers(lines)
}

// readOptOut reads the logins of an opt-out file. Blank lines and lines
// that start with a comment marker are skipped. No file means no logins.
func readOptOut(path string) ([]string, error) {
	if path == "" {
		return nil, nil
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var logins []string
	for line := range strings.SplitSeq(string(content), "\n") {
		login := strings.TrimSpace(line)
		if login == "" || strings.HasPrefix(login, commentMarker) {
			continue
		}
		logins = append(logins, login)
	}
	return logins, nil
}

// commitsOf lists the commits of every pull request among the threads.
func commitsOf(threads []*thread.Thread) []string {
	var oids []string
	for _, decoded := range threads {
		for _, commit := range decoded.Commits {
			oids = append(oids, commit.OID)
		}
	}
	return oids
}

// missingPulls lists the pull requests among the threads that have a
// commit the repository lacks.
func missingPulls(repository *patch.Git, threads []*thread.Thread) []int {
	var numbers []int
	for _, decoded := range threads {
		for _, commit := range decoded.Commits {
			if repository.Has(commit.OID) {
				continue
			}
			numbers = append(numbers, decoded.Number)
			break
		}
	}
	return numbers
}
