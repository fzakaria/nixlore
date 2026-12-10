package main

import (
	"flag"
	"fmt"

	"github.com/fzakaria/nixlore/internal/catalog"
	"github.com/fzakaria/nixlore/internal/github"
	"github.com/fzakaria/nixlore/internal/spool"
	"github.com/fzakaria/nixlore/internal/thread"
)

// runCatalog brings the catalog of a spool up to date with what the
// catalog records today, from the threads the spool already holds. The
// command asks GitHub nothing.
func runCatalog(args []string) error {
	flags := flag.NewFlagSet("catalog", flag.ContinueOnError)
	spoolDir := flags.String("spool", defaultSpool, "directory of the fetched threads")
	repositoryName := flags.String("repo", defaultRepository, "repository the threads are of, as owner/name")
	if err := flags.Parse(args); err != nil {
		return err
	}
	repo, err := parseRepository(*repositoryName)
	if err != nil {
		return err
	}
	store, err := spool.Open(*spoolDir)
	if err != nil {
		return err
	}

	// A thread is read from the spool the way the other commands read it.
	read := func(number int) (*thread.Thread, error) {
		raw, err := store.Get(number)
		if err != nil {
			return nil, err
		}
		return github.Decode(repo.Owner, repo.Name, raw)
	}
	refreshed, err := catalog.Refresh(store.Path(catalog.FileName), read)
	if err != nil {
		return err
	}
	fmt.Printf("refreshed %d entries of the catalog\n", refreshed)
	return nil
}
