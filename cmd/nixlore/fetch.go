package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"slices"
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

	// defaultJobs is how many threads are asked for at the same time.
	// GitHub answers one thread in about 0.7 s, and throttles a client
	// that keeps many requests open at once, so the number stays small.
	defaultJobs = 4
)

// runFetch is "nixlore fetch": it asks GitHub for threads, stores the
// answers in the spool, and prints the number of each thread it stored,
// one per line, for "nixlore mail" to read.
func runFetch(args []string) error {
	flags := flag.NewFlagSet("fetch", flag.ExitOnError)
	spoolDir := flags.String("spool", defaultSpool, "directory the fetched threads are kept in")
	repositoryName := flags.String("repo", defaultRepository, "repository to fetch from, as owner/name")
	sinceText := flags.String("since", "", "fetch every thread updated at or after this RFC 3339 instant")
	jobs := flags.Int("jobs", defaultJobs, "how many threads to ask GitHub for at the same time")
	missing := flags.Bool("missing", false, "of the given thread numbers, fetch only those the spool does not hold")
	reserve := flags.Int("reserve", github.DefaultReserve, "points of GitHub's hourly budget to leave unspent; at the reserve the fetch waits for the reset")
	flags.Usage = func() {
		fmt.Fprintf(flags.Output(), `usage: nixlore fetch [flags] [thread numbers]

With thread numbers, fetches those threads. With -since, fetches every
thread updated since that instant. With neither, fetches every thread
updated since the last such run, which the spool remembers.

A number GitHub has no issue or pull request for is skipped.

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
	client := &github.Client{Token: token, Reserve: *reserve}

	// A run that stops to wait for GitHub says so, so that a quiet log
	// is never a guess between waiting and hanging.
	client.Logf = func(format string, arguments ...any) {
		fmt.Fprintf(os.Stderr, format+"\n", arguments...)
	}

	// A backfill names whole ranges of numbers and wants only the gaps.
	if *missing {
		numbers = slices.DeleteFunc(numbers, store.Has)
	}

	// Ctrl-C stops between requests and leaves the spool consistent.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	// Without explicit numbers, the threads to fetch are those GitHub
	// says were updated. The run's start becomes the next watermark.
	started := time.Now()
	listing := len(flags.Args()) == 0
	if listing {
		since, err := fetchSince(store, *sinceText)
		if err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "listing threads of %s updated since %s\n", *repositoryName, since.Format(time.RFC3339))
		updates, err := client.UpdatedSince(ctx, repo.Owner, repo.Name, since)
		if err != nil {
			return err
		}

		// Every run lists the minutes before its watermark again. A
		// thread the spool already holds as GitHub lists it is skipped.
		held, err := catalog.Load(store.Path(catalog.FileName))
		if err != nil {
			return err
		}
		for _, update := range updates {
			if held.Current(update.Number, update.UpdatedAt) {
				continue
			}
			numbers = append(numbers, update.Number)
		}
		fmt.Fprintf(os.Stderr, "%d threads updated, %d of them already in the spool\n", len(updates), len(updates)-len(numbers))

		// Every thread fetched again leaves a stale line in the catalog.
		// The sync has just counted them, so the sync is where a catalog
		// with too many is compacted.
		if held.Bloated() {
			kept, dropped, err := catalog.Compact(store.Path(catalog.FileName))
			if err != nil {
				return err
			}
			fmt.Fprintf(os.Stderr, "compacted the catalog: kept %d lines, dropped %d\n", kept, dropped)
		}
	}

	// Fetch the threads, several at a time. Each answer is stored, added
	// to the catalog, and read for the addresses of its commits. The
	// handler runs for one answer at a time, so the files need no lock
	// within this run. The catalog has a lock of its own against the
	// other runs that write it.
	fmt.Fprintf(os.Stderr, "fetching %d threads\n", len(numbers))
	done := 0
	err = client.Threads(ctx, repo.Owner, repo.Name, numbers, *jobs, func(number int, raw json.RawMessage, err error) error {
		if errors.Is(err, github.ErrNotFound) {
			fmt.Fprintf(os.Stderr, "#%d is not an issue or a pull request, skipped\n", number)
			return nil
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

		done++
		if done%progressEvery == 0 {
			fmt.Fprintf(os.Stderr, "fetched %d of %d\n", done, len(numbers))
		}
		return nil
	})
	if err != nil {
		return err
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
