package web

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/fzakaria/nixlore/internal/catalog"
	"github.com/fzakaria/nixlore/internal/thread"
)

const (
	// pageSize is how many threads one page of the listing shows.
	pageSize = 50

	// rowLabelLimit is how many labels a row of the listing shows.
	rowLabelLimit = 4

	// The query parameters of the listing.
	kindParameter  = "kind"
	stateParameter = "state"
	pageParameter  = "page"

	// The values of kindParameter.
	kindPulls  = "pulls"
	kindIssues = "issues"
)

// The values of stateParameter, and the state each stands for.
var stateFilters = map[string]thread.State{
	"open":   thread.StateOpen,
	"merged": thread.StateMerged,
	"closed": thread.StateClosed,
}

// row is one thread in a listing.
type row struct {
	Number    int
	Path      string
	Title     string
	Kind      string
	State     stateView
	Author    string
	UpdatedAt time.Time
	Replies   int
	Labels    []string
}

// choice is one value of a filter, as a link.
type choice struct {
	Label    string
	URL      string
	Selected bool
}

// homePage is the data of the front page.
type homePage struct {
	site
	Total   int
	Matched int
	Rows    []row
	Kinds   []choice
	States  []choice

	// Newer and Older lead to the neighboring pages, when there are any.
	Newer string
	Older string

	// Examples are searches that show what the search can do.
	Examples []choice
}

// rowOf turns a catalog entry into a row.
func (s *Server) rowOf(entry catalog.Entry) row {
	labels := entry.Labels
	if len(labels) > rowLabelLimit {
		labels = labels[:rowLabelLimit]
	}
	return row{
		Number:    entry.Number,
		Path:      s.threadPath(entry.Number),
		Title:     entry.Title,
		Kind:      kindLabel(entry.Kind),
		State:     stateOf(entry.State, entry.Draft),
		Author:    login(entry.Author),
		UpdatedAt: entry.UpdatedAt,
		Replies:   entry.Replies,
		Labels:    labels,
	}
}

// listRoot serves the address of the list itself. public-inbox answers
// searches there, so the request is one of four things: a thread number
// typed into the search box, a search for a person to read, a search for
// a program to read, or a visit to the list.
func (s *Server) listRoot(writer http.ResponseWriter, request *http.Request) {
	parameters := request.URL.Query()
	query := strings.TrimSpace(parameters.Get(queryParameter))

	// A request that names a format is for a program.
	if parameters.Has(formatParameter) {
		s.proxy.ServeHTTP(writer, request)
		return
	}
	if query == "" {
		s.home(writer, request)
		return
	}

	// A bare number, with or without "#", is a thread.
	if number, err := strconv.Atoi(strings.TrimPrefix(query, "#")); err == nil && number > 0 {
		http.Redirect(writer, request, s.threadPath(number), http.StatusFound)
		return
	}
	s.search(writer, request, query)
}

// home serves the front page: the threads, the most recently updated
// first.
func (s *Server) home(writer http.ResponseWriter, request *http.Request) {
	loaded, err := s.catalog()
	if err != nil {
		http.Error(writer, "the catalog could not be read: "+err.Error(), http.StatusInternalServerError)
		return
	}

	// The filters and the page come from the query.
	parameters := request.URL.Query()
	kind := parameters.Get(kindParameter)
	state := parameters.Get(stateParameter)
	page, _ := strconv.Atoi(parameters.Get(pageParameter))
	if page < 1 {
		page = 1
	}
	var filter catalog.Filter
	switch kind {
	case kindPulls:
		filter.Kind = thread.KindPullRequest
	case kindIssues:
		filter.Kind = thread.KindIssue
	default:
		kind = ""
	}
	filter.State = stateFilters[state]
	if filter.State == "" {
		state = ""
	}

	data := homePage{site: s.site(""), Total: loaded.Len(), Matched: loaded.Count(filter)}
	for _, entry := range loaded.Recent(filter, (page-1)*pageSize, pageSize) {
		data.Rows = append(data.Rows, s.rowOf(entry))
	}

	// Each filter keeps the other's value and starts at the first page.
	link := func(kind, state string, page int) string {
		values := url.Values{}
		if kind != "" {
			values.Set(kindParameter, kind)
		}
		if state != "" {
			values.Set(stateParameter, state)
		}
		if page > 1 {
			values.Set(pageParameter, strconv.Itoa(page))
		}
		if len(values) == 0 {
			return "/"
		}
		return "/?" + values.Encode()
	}
	for _, option := range []struct{ label, value string }{{"everything", ""}, {"pull requests", kindPulls}, {"issues", kindIssues}} {
		data.Kinds = append(data.Kinds, choice{Label: option.label, URL: link(option.value, state, 1), Selected: kind == option.value})
	}
	for _, option := range []string{"", "open", "merged", "closed"} {
		label := option
		if label == "" {
			label = "any state"
		}
		data.States = append(data.States, choice{Label: label, URL: link(kind, option, 1), Selected: state == option})
	}

	// The neighboring pages.
	if page > 1 {
		data.Newer = link(kind, state, page-1)
	}
	if page*pageSize < data.Matched {
		data.Older = link(kind, state, page+1)
	}

	data.Examples = s.examples()
	s.render(writer, http.StatusOK, pageHome, data)
}

// examples are searches that show the prefixes worth knowing. Each is a
// link that runs the search.
func (s *Server) examples() []choice {
	queries := []string{
		"dfn:pkgs/by-name/he/hello",
		"login:r-ryantm",
		`s:"init at"`,
		"finalAttrs d:2026-12-01..",
	}
	examples := make([]choice, 0, len(queries))
	for _, query := range queries {
		values := url.Values{queryParameter: {query}}
		examples = append(examples, choice{Label: query, URL: "/" + s.List.Name + "/?" + values.Encode()})
	}
	return examples
}
