package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"time"

	"github.com/fzakaria/nixlore/internal/catalog"
	"github.com/fzakaria/nixlore/internal/github"
	"github.com/fzakaria/nixlore/internal/identity"
	"github.com/fzakaria/nixlore/internal/spool"
)

const (
	// tokenVariable is the environment variable the GitHub token is
	// read from. A token on the command line would show in `ps`.
	tokenVariable = "GITHUB_TOKEN"

	// watermarkOverlap is how far before the watermark a run lists
	// updates again. GitHub's updatedAt and the clock of the machine
	// that set the watermark need not agree to the second.
	watermarkOverlap = 5 * time.Minute

	// progressEvery is how many threads pass between progress lines.
	progressEvery = 100
)

// runFetch is "nixlore fetch": it asks GitHub for threads, stores the
// answers in the spool, and prints the number of each thread it stored,
// one per line, for "nixlore mail" to read.
func runFetch(args []string) error {
	flags := flag.NewFlagSet("fetch", flag.ExitOnError)
	spoolDir := flags.String("spool", defaultSpool, "directory the fetched threads are kept in")
	repositoryName := flags.String("repo", defaultRepository, "repository to fetch from, as owner/name")
	sinceText := flags.String("since", "", "fetch every thread updated at or after this RFC 3339 instant")
	flags.Usage = func() {
		fmt.Fprintf(flags.Output(), `usage: nixlore fetch [flags] [thread numbers]

With thread numbers, fetches those threads. With -since, fetches every
thread updated since that instant. With neither, fetches every thread
updated since the last such run, which the spool remembers.

The GitHub token is read from $%s.

`, tokenVariable)
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		return err
	}

	// Everything the command needs, checked before the first request.
	repo, err := parseRepository(*repositoryName)
	if err != nil {
		return err
	}
	numbers, err := parseNumbers(flags.Args())
	if err != nil {
		return err
	}
	token := os.Getenv(tokenVariable)
	if token == "" {
		return fmt.Errorf("$%s is not set", tokenVariable)
	}
	store, err := spool.Open(*spoolDir)
	if err != nil {
		return err
	}
	book, err := identity.Load(store.Path(spool.IdentitiesFile))
	if err != nil {
		return err
	}
	client := &github.Client{Token: token}

	// Ctrl-C stops between requests and leaves the spool consistent.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	// Without explicit numbers, the threads to fetch are those GitHub
	// says were updated. The run's start becomes the next watermark.
	started := time.Now()
	listing := len(numbers) == 0
	if listing {
		since, err := fetchSince(store, *sinceText)
		if err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "listing threads of %s updated since %s\n", *repositoryName, since.Format(time.RFC3339))
		numbers, err = client.UpdatedSince(ctx, repo.Owner, repo.Name, since)
		if err != nil {
			return err
		}
	}

	// Fetch each thread, store it, add it to the catalog, and learn
	// addresses from its commits.
	fmt.Fprintf(os.Stderr, "fetching %d threads\n", len(numbers))
	for position, number := range numbers {
		raw, err := client.Thread(ctx, repo.Owner, repo.Name, number)
		if errors.Is(err, github.ErrNotFound) {
			fmt.Fprintf(os.Stderr, "#%d is not an issue or a pull request, skipped\n", number)
			continue
		}
		if err != nil {
			return err
		}
		decoded, err := github.Decode(repo.Owner, repo.Name, raw)
		if err != nil {
			return fmt.Errorf("#%d: %w", number, err)
		}
		if err := store.Put(number, raw); err != nil {
			return err
		}
		if err := catalog.Append(store.Path(catalog.FileName), catalog.FromThread(decoded)); err != nil {
			return err
		}
		book.Observe(decoded)
		fmt.Println(number)

		done := position + 1
		if done%progressEvery == 0 {
			fmt.Fprintf(os.Stderr, "fetched %d of %d\n", done, len(numbers))
		}
	}

	// The watermark moves only after every listed thread is stored, so
	// an interrupted run is repeated whole.
	if err := book.Save(store.Path(spool.IdentitiesFile)); err != nil {
		return err
	}
	if !listing {
		return nil
	}
	return store.SetWatermark(started)
}

// fetchSince works out the instant a listing run starts from: the -since
// flag when it is given, else the spool's watermark less an overlap.
func fetchSince(store *spool.Spool, sinceText string) (time.Time, error) {
	if sinceText != "" {
		since, err := time.Parse(time.RFC3339, sinceText)
		if err != nil {
			return time.Time{}, fmt.Errorf("-since: %w", err)
		}
		return since, nil
	}
	mark, ok, err := store.Watermark()
	if err != nil {
		return time.Time{}, err
	}
	if !ok {
		return time.Time{}, errors.New("the spool has no watermark yet: give thread numbers or -since")
	}
	return mark.Add(-watermarkOverlap), nil
}
