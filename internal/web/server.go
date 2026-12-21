// Package web is the site of nixlore: pages about threads, rendered from
// what GitHub answered, in front of a public-inbox that serves the same
// threads as mail.
//
// The pages are for reading in a browser: a thread with its state, its
// patches and its discussion on one page, linked back to GitHub. Anything
// a program reads (a raw message, an mbox, an Atom feed, a git clone) is
// passed to public-inbox untouched, and all of public-inbox's own
// interface stays reachable under /lore/.
package web

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fzakaria/nixlore/internal/catalog"
	"github.com/fzakaria/nixlore/internal/mail"
	"github.com/fzakaria/nixlore/internal/spool"
	"github.com/fzakaria/nixlore/internal/thread"
)

//go:embed templates/*.html static/*
var assets embed.FS

const (
	// lorePrefix is where public-inbox's own interface is reachable.
	lorePrefix = "/lore"

	// staticPrefix is where the stylesheet is served from.
	staticPrefix = "/static/"

	// stylePath is the stylesheet inside the embedded files.
	stylePath = "static/style.css"

	// styleHashLength is how much of the stylesheet's hash goes into its
	// address, so a new stylesheet is never served from an old cache.
	styleHashLength = 12

	// staticCacheControl lets a browser keep the stylesheet for a year.
	// The address changes when the content does.
	staticCacheControl = "public, max-age=31536000, immutable"

	// contentSecurityPolicy forbids everything a page of text does not
	// need. The pages show HTML that GitHub rendered from what anybody
	// typed, so no script may ever run on them.
	contentSecurityPolicy = "default-src 'none'; style-src 'self'; img-src 'self' https: data:; form-action 'self'; base-uri 'none'; frame-ancestors 'none'"

	// catalogCheckInterval is how often the catalog file is checked for
	// a change, at most.
	catalogCheckInterval = 2 * time.Second

	// forwardedProtoHeader carries the scheme the visitor used, set by
	// the proxy in front of the site.
	forwardedProtoHeader = "X-Forwarded-Proto"

	// The query parameters of public-inbox: the search, and the format
	// of the answer. A request that names a format is for a program.
	queryParameter  = "q"
	formatParameter = "x"

	// timeParameter is the query parameter of public-inbox's listing of
	// the threads up to a time. public-inbox links every message to the
	// list with the time of the message.
	timeParameter = "t"

	// atomFormat is the value of formatParameter for an Atom feed.
	atomFormat = "A"

	// dateLayout is how the pages write an instant, in UTC.
	dateLayout = "2006-01-02 15:04"

	// day is the length of a day, and ageInDaysFrom is the age from
	// which an age is worded in days.
	day           = 24 * time.Hour
	ageInDaysFrom = 2 * day

	// shortOIDLength is how much of a commit ID the pages show.
	shortOIDLength = 12
)

// The names of the page templates.
const (
	pageHome     = "home"
	pageThread   = "thread"
	pageSearch   = "search"
	pageNotFound = "notfound"
	pageHelp     = "help"
	pageClone    = "clone"
	pagePerson   = "person"
	pageStats    = "stats"
)

// Config is what a site is built from.
type Config struct {
	// List is the mailing list the Message-IDs belong to.
	List mail.List

	// Owner and Repo name the GitHub repository.
	Owner string
	Repo  string

	// Spool holds the threads and the catalog.
	Spool *spool.Spool

	// Upstream is the address of public-inbox-httpd, which also holds
	// the patches the pages show.
	Upstream *url.URL

	// Build names the build of the site, shown in the footer.
	Build string

	// Mirror is where the parts of the archive are mirrored, if anywhere.
	Mirror Mirror

	// Now is the clock ages are measured against. Nil means time.Now.
	Now func() time.Time
}

// Server is the site.
type Server struct {
	Config
	pages    map[string]*template.Template
	proxy    *httputil.ReverseProxy
	client   *http.Client
	styleURL string

	// The catalog follows its file: what the fetcher appends is read
	// at the next look.
	catalogMutex sync.Mutex

	// summaryOf is the catalog the held summary was counted from. The
	// statistics page counts a catalog once for each load.
	summaryMutex    sync.Mutex
	summaryOf       *catalog.Catalog
	summaryHeld     *summary
	catalogLoaded   *catalog.Catalog
	catalogFollower *catalog.Follower
	catalogChecked  time.Time
}

// site is what every page knows about the site.
type site struct {
	List     string
	Owner    string
	Repo     string
	Build    string
	StyleURL string

	// Query is the search the visitor made, shown again in the box.
	Query string

	// Synced says when the archive was last synced with GitHub: as an
	// age, and as an instant. Both are empty for a spool that was never
	// synced.
	SyncedAge string
	SyncedAt  string
}

// New builds a site.
func New(config Config) (*Server, error) {
	server := &Server{Config: config, pages: map[string]*template.Template{}}
	server.client = &http.Client{Timeout: searchTimeout}

	// Each page is the base template with the page's own blocks.
	for _, page := range []string{pageHome, pageThread, pageSearch, pageNotFound, pageHelp, pageClone, pagePerson, pageStats} {
		parsed, err := template.New("base.html").Funcs(templateFuncs).ParseFS(assets, "templates/base.html", "templates/"+page+".html")
		if err != nil {
			return nil, fmt.Errorf("parse %s page: %w", page, err)
		}
		server.pages[page] = parsed
	}

	// The stylesheet's address carries a hash of its content.
	style, err := assets.ReadFile(stylePath)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(style)
	server.styleURL = staticPrefix + "style.css?v=" + hex.EncodeToString(digest[:])[:styleHashLength]

	// The proxy to public-inbox keeps the visitor's host and scheme,
	// which public-inbox puts into the addresses of its feeds.
	server.proxy = &httputil.ReverseProxy{
		Rewrite: func(request *httputil.ProxyRequest) {
			request.SetURL(config.Upstream)
			request.Out.Host = request.In.Host
			request.SetXForwarded()
			if proto := request.In.Header.Get(forwardedProtoHeader); proto != "" {
				request.Out.Header.Set(forwardedProtoHeader, proto)
			}
		},
	}
	return server, nil
}

// Handler returns the handler of the whole site.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	list := "/" + s.List.Name + "/"

	// The pages of the site.
	mux.HandleFunc("GET /{$}", s.home)
	mux.HandleFunc("GET "+list+"{$}", s.listRoot)
	mux.HandleFunc("GET "+list+"{id}", s.threadOrProxy)
	mux.HandleFunc("GET "+list+"{id}/{rest...}", s.messageOrProxy)

	// The two guides: how to search, and how to take the archive away.
	mux.HandleFunc("GET "+helpPath, s.help)
	mux.HandleFunc("GET "+clonePath, s.clone)

	// The archive counted by year and month.
	mux.HandleFunc("GET "+statsPath, s.stats)

	// The page of a GitHub account.
	mux.HandleFunc("GET "+personPrefix+"{"+loginValue+"}", s.person)

	// What crawlers are asked to leave alone.
	mux.HandleFunc("GET "+robotsPath, s.robots)

	// The stylesheet.
	static, err := fs.Sub(assets, "static")
	if err != nil {
		panic(err)
	}
	files := http.StripPrefix(staticPrefix, http.FileServerFS(static))
	mux.HandleFunc("GET "+staticPrefix, func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Cache-Control", staticCacheControl)
		files.ServeHTTP(writer, request)
	})

	// Everything else is public-inbox's, under its own paths and, with
	// its whole interface, under /lore/.
	lore := http.StripPrefix(lorePrefix, s.proxy)
	mux.Handle(lorePrefix+"/", lore)
	mux.Handle("/", s.proxy)

	// A clone of a part starts with the part's refs, under the short
	// address of the part and under the address of the part's
	// repository. A mirrored part is cloned from the mirror.
	part := "{" + partValue + "}" + refsPath
	mux.HandleFunc("GET "+list+part, s.partRefs(s.proxy))
	mux.HandleFunc("GET "+list+partsDirectory+part, s.partRefs(s.proxy))
	mux.HandleFunc("GET "+lorePrefix+list+part, s.partRefs(lore))
	mux.HandleFunc("GET "+lorePrefix+list+partsDirectory+part, s.partRefs(lore))

	// Text goes out compressed, whichever of the handlers wrote the text.
	return compress(mux)
}

// site returns what every page knows, for a request.
func (s *Server) site(query string) site {
	known := site{
		List:     s.List.Name,
		Owner:    s.Owner,
		Repo:     s.Repo,
		Build:    s.Build,
		StyleURL: s.styleURL,
		Query:    query,
	}

	// The spool's watermark is when the last sync asked GitHub what had
	// changed. A spool filled by hand has none, and the page says nothing.
	mark, ok, err := s.Spool.Watermark()
	if err != nil || !ok {
		return known
	}
	known.SyncedAge = age(s.now().Sub(mark))
	known.SyncedAt = mark.UTC().Format(dateLayout) + " UTC"
	return known
}

// now reads the clock of the site.
func (s *Server) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// age words how long ago something happened, to the nearest unit a reader
// cares about. An instant in the future, which two clocks that disagree
// produce, is worded like one in the last minute.
func age(elapsed time.Duration) string {
	plural := func(count int, unit string) string {
		if count == 1 {
			return "1 " + unit + " ago"
		}
		return strconv.Itoa(count) + " " + unit + "s ago"
	}
	switch {
	case elapsed < time.Minute:
		return "just now"
	case elapsed < time.Hour:
		return plural(int(elapsed/time.Minute), "minute")
	case elapsed < ageInDaysFrom:
		return plural(int(elapsed/time.Hour), "hour")
	default:
		return plural(int(elapsed/day), "day")
	}
}

// render writes a page with a status.
func (s *Server) render(writer http.ResponseWriter, status int, page string, data any) {
	header := writer.Header()
	header.Set("Content-Type", "text/html; charset=utf-8")
	header.Set("Content-Security-Policy", contentSecurityPolicy)
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Referrer-Policy", "no-referrer")

	// The page is rendered before the status is sent, so a template that
	// fails becomes an error and not half a page.
	var body strings.Builder
	if err := s.pages[page].ExecuteTemplate(&body, "base.html", data); err != nil {
		http.Error(writer, "the page could not be rendered: "+err.Error(), http.StatusInternalServerError)
		return
	}
	writer.WriteHeader(status)
	_, _ = writer.Write([]byte(body.String()))
}

// catalog returns the catalog, with the lines read that were appended to
// its file since the last look.
func (s *Server) catalog() (*catalog.Catalog, error) {
	s.catalogMutex.Lock()
	defer s.catalogMutex.Unlock()

	// A catalog checked a moment ago is fresh enough.
	recentlyChecked := time.Since(s.catalogChecked) < catalogCheckInterval
	if s.catalogLoaded != nil && recentlyChecked {
		return s.catalogLoaded, nil
	}
	s.catalogChecked = time.Now()

	// The follower reads only what is new, so a look at a long file
	// that grew by a few lines costs little.
	if s.catalogFollower == nil {
		s.catalogFollower = catalog.NewFollower(s.Spool.Path(catalog.FileName))
	}
	loaded, err := s.catalogFollower.Catalog()
	if err != nil {
		return nil, err
	}
	s.catalogLoaded = loaded
	return loaded, nil
}

// threadPath is the address of a thread's page.
func (s *Server) threadPath(number int) string {
	return "/" + s.List.Name + "/" + strconv.Itoa(number)
}

// messagePath is the address of a message at public-inbox, with a suffix
// such as "raw" or "t.mbox.gz".
func (s *Server) messagePath(id, suffix string) string {
	return "/" + s.List.Name + "/" + unbracket(id) + "/" + suffix
}

// unbracket takes the angle brackets off a Message-ID.
func unbracket(id string) string {
	return strings.TrimSuffix(strings.TrimPrefix(id, "<"), ">")
}

// anchor is the fragment of a message on its thread's page: the part of
// the Message-ID after the thread's number. The thread itself has none.
func anchor(id string) string {
	local, _, _ := strings.Cut(unbracket(id), "@")
	_, rest, _ := strings.Cut(local, ".")
	return rest
}

// stateView is how a thread's state is shown: a word and a CSS class.
type stateView struct {
	Label string
	Class string
}

// stateOf works out how to show the state of a thread. An open pull
// request that is a draft is shown as a draft.
func stateOf(state thread.State, draft bool) stateView {
	switch {
	case state == thread.StateMerged:
		return stateView{Label: "merged", Class: "merged"}
	case state == thread.StateClosed:
		return stateView{Label: "closed", Class: "closed"}
	case draft:
		return stateView{Label: "draft", Class: "draft"}
	case state == thread.StateOpen:
		return stateView{Label: "open", Class: "open"}
	default:
		return stateView{Label: "unknown", Class: "unknown"}
	}
}

// kindLabel is what a kind of thread is called on a page.
func kindLabel(kind thread.Kind) string {
	if kind == thread.KindPullRequest {
		return "pull request"
	}
	return "issue"
}

// login is the account to show for a login GitHub may have left empty.
func login(name string) string {
	if name == "" {
		return thread.GhostLogin
	}
	return name
}

// templateFuncs are the functions the templates call.
var templateFuncs = template.FuncMap{
	// date writes an instant in UTC.
	"date": func(at time.Time) string {
		return at.UTC().Format(dateLayout)
	},
	// short abbreviates a commit ID.
	"short": func(oid string) string {
		if len(oid) > shortOIDLength {
			return oid[:shortOIDLength]
		}
		return oid
	},
	// userURL is the page of an account on the site.
	"userURL": personURL,
	// labelURL is the listing of the threads with a label.
	"labelURL": labelURL,
	// count writes a whole number with commas, span a duration and
	// percent a share.
	"count": count,
	"span":  spanText,
	"percent": func(share float64) string {
		return decimal(roundTenth(share)) + "%"
	},
	// mark hands a column to the template that draws it, with the
	// measures of the chart the column is part of.
	"mark": func(column chartColumn, chart columnChart) markView {
		return markView{chartColumn: column, Top: chart.Top, PlotHeight: round(chart.Baseline - chart.Top), LabelY: chart.LabelY}
	},
	"login": login,
}
