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
// catalog records today, from the threads the spool already holds, and
// then drops the lines that no longer count. The command asks GitHub
// nothing, and may run beside a fetch.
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
	path := store.Path(catalog.FileName)
	refreshed, err := catalog.Refresh(path, read)
	if err != nil {
		return err
	}
	fmt.Printf("refreshed %d entries of the catalog\n", refreshed)

	// A refresh leaves a stale line for every entry it rewrote.
	kept, dropped, err := catalog.Compact(path)
	if err != nil {
		return err
	}
	fmt.Printf("compacted the catalog: kept %d lines, dropped %d\n", kept, dropped)
	return nil
}
