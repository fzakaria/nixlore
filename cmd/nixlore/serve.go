package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/fzakaria/nixlore/internal/mail"
	"github.com/fzakaria/nixlore/internal/spool"
	"github.com/fzakaria/nixlore/internal/web"
)

const (
	// defaultListen is where the site listens.
	defaultListen = "127.0.0.1:8000"

	// defaultUpstream is where public-inbox-httpd listens.
	defaultUpstream = "http://127.0.0.1:8001"

	// readHeaderTimeout bounds how long a client may take to send the
	// head of a request.
	readHeaderTimeout = 10 * time.Second

	// shutdownTimeout bounds how long open requests get to finish when
	// the server is told to stop.
	shutdownTimeout = 10 * time.Second
)

// runServe is "nixlore serve": the site, in front of public-inbox.
func runServe(args []string) error {
	flags := flag.NewFlagSet("serve", flag.ExitOnError)
	spoolDir := flags.String("spool", defaultSpool, "directory the fetched threads are kept in")
	repositoryName := flags.String("repo", defaultRepository, "repository the threads are of, as owner/name")
	domain := flags.String("domain", defaultDomain, "host of the list, which every Message-ID ends in")
	listName := flags.String("list", "", "name of the list (default: the repository's name)")
	listen := flags.String("listen", defaultListen, "address the site listens on")
	upstream := flags.String("upstream", defaultUpstream, "address of public-inbox-httpd")
	mirror := flags.String("mirror", "", "address of a part's repository at a mirror, without the part's number (default: no mirror)")
	mirrored := flags.String("mirrored", "", "directory with a file per mirrored part, touched after each push of the part")
	flags.Usage = func() {
		fmt.Fprint(flags.Output(), `usage: nixlore serve [flags]

Serves the pages of the archive from the spool and from the patches
public-inbox holds, and passes everything a program reads (raw messages,
mboxes, feeds, git) to public-inbox-httpd. With -mirror and -mirrored, a
clone of a part that was pushed to the mirror in the last hour is sent to
the mirror.

`)
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		return err
	}

	// Everything the site needs, checked before the first request.
	repo, err := parseRepository(*repositoryName)
	if err != nil {
		return err
	}
	store, err := spool.Open(*spoolDir)
	if err != nil {
		return err
	}
	target, err := url.Parse(*upstream)
	if err != nil || target.Host == "" {
		return fmt.Errorf("upstream %q is not a URL", *upstream)
	}
	if (*mirror == "") != (*mirrored == "") {
		return errors.New("-mirror and -mirrored go together")
	}
	list := mail.List{Name: *listName, Domain: *domain}
	if list.Name == "" {
		list.Name = repo.Name
	}
	config := web.Config{
		List:     list,
		Owner:    repo.Owner,
		Repo:     repo.Name,
		Spool:    store,
		Upstream: target,
		Build:    build,
		Mirror:   web.Mirror{Prefix: *mirror, Marks: *mirrored},
	}
	site, err := web.New(config)
	if err != nil {
		return err
	}

	// Serve until a signal asks the server to stop.
	server := &http.Server{
		Addr:              *listen,
		Handler:           site.Handler(),
		ReadHeaderTimeout: readHeaderTimeout,
	}
	stop, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	failed := make(chan error, 1)
	go func() {
		failed <- server.ListenAndServe()
	}()
	fmt.Fprintf(os.Stderr, "serving %s on http://%s, public-inbox at %s\n", list.Name, *listen, target)

	select {
	case err := <-failed:
		return err
	case <-stop.Done():
	}

	// Let open requests finish.
	deadline, release := context.WithTimeout(context.Background(), shutdownTimeout)
	defer release()
	if err := server.Shutdown(deadline); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
