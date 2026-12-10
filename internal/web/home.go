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
	labelParameter = "label"
	monthParameter = "month"
	sortParameter  = "sort"
	pageParameter  = "page"

	// monthLayout is how a month is written in an address: 2026-12.
	monthLayout = "2006-01"

	// homePath is the address of the front page, and personPrefix
	// starts the address of an account's page.
	homePath     = "/"
	personPrefix = "/u/"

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

// The values of sortParameter, and the order each stands for. The order
// without a value is by update.
var sortOrders = map[string]catalog.Order{
	"newest":  catalog.OrderNewest,
	"oldest":  catalog.OrderOldest,
	"replies": catalog.OrderReplies,
}

// sortChoices are the orders a listing offers, as the value of
// sortParameter and the words of the link.
var sortChoices = []struct{ value, label string }{
	{"", "updated"},
	{"newest", "newest"},
	{"oldest", "oldest"},
	{"replies", "most replies"},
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

	// Labels are the first labels of the thread, each a link to the
	// threads that carry the label.
	Labels []choice
}

// choice is one value of a filter, as a link.
type choice struct {
	Label    string
	URL      string
	Selected bool
}

// listing is a page of threads with the filters that led to the page.
// The front page and the page of an account both show one.
type listing struct {
	// Total counts the threads before the filters, and Matched after.
	Total   int
	Matched int
	Rows    []row
	Kinds   []choice
	States  []choice
	Sorts   []choice

	// Active are the filters in force that no row of choices shows: a
	// label and a month. The link of each removes the filter.
	Active []choice

	// Previous and Next lead to the neighboring pages, when there are
	// any.
	Previous string
	Next     string
}

// listingQuery is what the address of a listing asks for.
type listingQuery struct {
	// Base is the path of the listing: the front page, or the page of
	// an account.
	Base string

	Kind  string
	State string
	Label string
	Month string
	Sort  string
	Page  int
}

// url returns the address that asks for the query. A value that is the
// default is left out, so the address of the plain listing is its path.
func (q listingQuery) url() string {
	values := url.Values{}
	for parameter, value := range map[string]string{
		kindParameter:  q.Kind,
		stateParameter: q.State,
		labelParameter: q.Label,
		monthParameter: q.Month,
		sortParameter:  q.Sort,
	} {
		if value != "" {
			values.Set(parameter, value)
		}
	}
	if q.Page > 1 {
		values.Set(pageParameter, strconv.Itoa(q.Page))
	}
	if len(values) == 0 {
		return q.Base
	}
	return q.Base + "?" + values.Encode()
}

// labelURL returns the address of the front page's listing of the threads
// with a label.
func labelURL(label string) string {
	return listingQuery{Base: homePath, Label: label}.url()
}

// personURL returns the address of an account's page.
func personURL(name string) string {
	return personPrefix + url.PathEscape(login(name))
}

// homePage is the data of the front page.
type homePage struct {
	site
	Listing listing

	// Examples are searches that show what the search can do.
	Examples []choice
}

// rowOf turns a catalog entry into a row.
func (s *Server) rowOf(entry catalog.Entry) row {
	names := entry.Labels
	if len(names) > rowLabelLimit {
		names = names[:rowLabelLimit]
	}
	labels := make([]choice, 0, len(names))
	for _, name := range names {
		labels = append(labels, choice{Label: name, URL: labelURL(name)})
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
	data := homePage{site: s.site(""), Examples: s.examples()}
	data.Listing = s.listing(loaded, request, homePath, catalog.Filter{})
	s.render(writer, http.StatusOK, pageHome, data)
}

// listing reads the filters, the order and the page from the address of a
// request, and returns that page of the catalog. The scope is a filter
// the address cannot lift, such as the author on an account's page, and
// base is the path the links of the listing lead back to.
func (s *Server) listing(loaded *catalog.Catalog, request *http.Request, base string, scope catalog.Filter) listing {
	parameters := request.URL.Query()
	query := listingQuery{
		Base:  base,
		Kind:  parameters.Get(kindParameter),
		State: parameters.Get(stateParameter),
		Label: parameters.Get(labelParameter),
		Month: parameters.Get(monthParameter),
		Sort:  parameters.Get(sortParameter),
	}
	query.Page, _ = strconv.Atoi(parameters.Get(pageParameter))
	if query.Page < 1 {
		query.Page = 1
	}

	// A value the listing does not know is dropped, so the links of the
	// page do not carry the value on.
	filter := scope
	switch query.Kind {
	case kindPulls:
		filter.Kind = thread.KindPullRequest
	case kindIssues:
		filter.Kind = thread.KindIssue
	default:
		query.Kind = ""
	}
	filter.State = stateFilters[query.State]
	if filter.State == "" {
		query.State = ""
	}
	filter.Label = query.Label
	if month, err := time.Parse(monthLayout, query.Month); err == nil {
		filter.CreatedFrom, filter.CreatedBefore = month, month.AddDate(0, 1, 0)
	} else {
		query.Month = ""
	}
	order, known := sortOrders[query.Sort]
	if !known {
		query.Sort = ""
	}

	page := listing{Total: loaded.Count(scope), Matched: loaded.Count(filter)}
	for _, entry := range loaded.List(filter, order, (query.Page-1)*pageSize, pageSize) {
		page.Rows = append(page.Rows, s.rowOf(entry))
	}

	// Each row of choices keeps the other filters and starts at the
	// first page.
	first := query
	first.Page = 1
	for _, option := range []struct{ label, value string }{{"everything", ""}, {"pull requests", kindPulls}, {"issues", kindIssues}} {
		target := first
		target.Kind = option.value
		page.Kinds = append(page.Kinds, choice{Label: option.label, URL: target.url(), Selected: query.Kind == option.value})
	}
	for _, option := range []string{"", "open", "merged", "closed"} {
		label := option
		if label == "" {
			label = "any state"
		}
		target := first
		target.State = option
		page.States = append(page.States, choice{Label: label, URL: target.url(), Selected: query.State == option})
	}
	for _, option := range sortChoices {
		target := first
		target.Sort = option.value
		page.Sorts = append(page.Sorts, choice{Label: option.label, URL: target.url(), Selected: query.Sort == option.value})
	}

	// A label and a month have no row of choices, so each is shown with
	// a link that removes the filter.
	if query.Label != "" {
		target := first
		target.Label = ""
		page.Active = append(page.Active, choice{Label: query.Label, URL: target.url()})
	}
	if query.Month != "" {
		target := first
		target.Month = ""
		page.Active = append(page.Active, choice{Label: "opened " + query.Month, URL: target.url()})
	}

	// The neighboring pages.
	if query.Page > 1 {
		target := query
		target.Page--
		page.Previous = target.url()
	}
	if query.Page*pageSize < page.Matched {
		target := query
		target.Page++
		page.Next = target.url()
	}
	return page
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
		examples = append(examples, choice{Label: query, URL: s.searchURL(query)})
	}
	return examples
}
