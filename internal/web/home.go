package web

import (
	"net/http"
	"net/url"
	"regexp"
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
	kindParameter   = "kind"
	stateParameter  = "state"
	labelParameter  = "label"
	openedParameter = "opened"
	sortParameter   = "sort"
	pageParameter   = "page"

	// monthLayout and yearLayout are how a month and a year are written
	// in an address: 2026-12 and 2026.
	monthLayout = "2006-01"
	yearLayout  = "2006"

	// monthNameLayout is how the control that picks a period names a
	// month of a year, and periodMonthLayout how the control names the
	// month in force.
	monthNameLayout   = "Jan"
	periodMonthLayout = "Jan 2006"

	// The words of the control that picks the period a thread was
	// opened in.
	openedPrefix = "opened "
	anyPeriod    = "any time"

	// The words before the date of a row: the day of the last update,
	// or the day the thread was opened.
	stampUpdated = "updated"
	stampOpened  = "opened"

	// homePath is the address of the front page, and personPrefix
	// starts the address of an account's page.
	homePath     = "/"
	personPrefix = "/u/"

	// The values of kindParameter.
	kindPulls  = "pulls"
	kindIssues = "issues"
)

// accountSign starts a login typed into the search box, as GitHub writes
// a mention.
const accountSign = "@"

// loginPattern matches a whole GitHub login: letters, digits and hyphens,
// and the "[bot]" that ends the login of an app.
var loginPattern = regexp.MustCompile(`^[A-Za-z0-9-]+(\[bot\])?$`)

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
	Number  int
	Path    string
	Title   string
	Kind    string
	State   stateView
	Author  string
	Replies int

	// Stamp says which day At is: the day of the last update, or the
	// day the thread was opened in a listing that goes by that day.
	Stamp string
	At    time.Time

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

	// Opened picks the period the threads were opened in.
	Opened periodPicker

	// Active are the filters in force that no control shows: a label.
	// The link of each removes the filter.
	Active []choice

	// Previous and Next lead to the neighboring pages, when there are
	// any.
	Previous string
	Next     string
}

// periodPicker is the control that picks the period a thread was opened
// in: a year or a month of the ones the archive holds a thread of.
type periodPicker struct {
	// Label names the period in force, or says that there is none.
	Label    string
	Selected bool

	// Any lifts the period.
	Any choice

	// Years are the years to pick from, the latest first.
	Years []periodYear
}

// periodYear is one year of a periodPicker.
type periodYear struct {
	Year choice

	// Months are the twelve months of the year. A month without a
	// thread has no URL.
	Months []choice
}

// period is a span of time a thread may have been opened in.
type period struct {
	// From is the first instant of the period and Before the first
	// instant after the period.
	From   time.Time
	Before time.Time

	// Label names the period for a reader.
	Label string
}

// parsePeriod reads a period from an address: a month as 2026-12, or a
// year as 2026.
func parsePeriod(value string) (period, bool) {
	if month, err := time.Parse(monthLayout, value); err == nil {
		return period{From: month, Before: month.AddDate(0, 1, 0), Label: month.Format(periodMonthLayout)}, true
	}
	if year, err := time.Parse(yearLayout, value); err == nil {
		return period{From: year, Before: year.AddDate(1, 0, 0), Label: value}, true
	}
	return period{}, false
}

// listingQuery is what the address of a listing asks for.
type listingQuery struct {
	// Base is the path of the listing: the front page, or the page of
	// an account.
	Base string

	Kind  string
	State string
	Label string

	// Opened is the period the threads were opened in, as a month or a
	// year.
	Opened string

	Sort string
	Page int
}

// url returns the address that asks for the query. A value that is the
// default is left out, so the address of the plain listing is its path.
func (q listingQuery) url() string {
	values := url.Values{}
	for parameter, value := range map[string]string{
		kindParameter:   q.Kind,
		stateParameter:  q.State,
		labelParameter:  q.Label,
		openedParameter: q.Opened,
		sortParameter:   q.Sort,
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
		Number:  entry.Number,
		Path:    s.threadPath(entry.Number),
		Title:   entry.Title,
		Kind:    kindLabel(entry.Kind),
		State:   stateOf(entry.State, entry.Draft),
		Author:  login(entry.Author),
		Replies: entry.Replies,
		Stamp:   stampUpdated,
		At:      entry.UpdatedAt,
		Labels:  labels,
	}
}

// listRoot serves the address of the list itself. public-inbox answers
// searches there, so the request is one of six things: a thread number
// or a login typed into the search box, a search for a person to read, a
// search for a program to read, public-inbox's listing at a time, or a
// visit to the list.
func (s *Server) listRoot(writer http.ResponseWriter, request *http.Request) {
	parameters := request.URL.Query()
	query := strings.TrimSpace(parameters.Get(queryParameter))

	// A request that names a format is for a program.
	if parameters.Has(formatParameter) {
		s.proxy.ServeHTTP(writer, request)
		return
	}

	// The front page has no listing by time, and public-inbox has one
	// under lorePrefix. Without the redirect the request would get the
	// front page, whatever time the request names.
	if query == "" && parameters.Has(timeParameter) {
		http.Redirect(writer, request, lorePrefix+request.URL.RequestURI(), http.StatusFound)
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

	// An at sign and a login is the page of an account.
	if name, found := strings.CutPrefix(query, accountSign); found && loginPattern.MatchString(name) {
		http.Redirect(writer, request, personURL(name), http.StatusFound)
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
		Base:   base,
		Kind:   parameters.Get(kindParameter),
		State:  parameters.Get(stateParameter),
		Label:  parameters.Get(labelParameter),
		Opened: parameters.Get(openedParameter),
		Sort:   parameters.Get(sortParameter),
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
	opened, inPeriod := parsePeriod(query.Opened)
	if inPeriod {
		filter.CreatedFrom, filter.CreatedBefore = opened.From, opened.Before
	} else {
		query.Opened = ""
	}
	order, known := sortOrders[query.Sort]
	if !known {
		query.Sort = ""
	}

	page := listing{Total: loaded.Count(scope), Matched: loaded.Count(filter)}

	// A listing that goes by the day a thread was opened, because of
	// its period or its order, shows that day in its rows.
	byOpened := inPeriod || order == catalog.OrderNewest || order == catalog.OrderOldest
	for _, entry := range loaded.List(filter, order, (query.Page-1)*pageSize, pageSize) {
		listed := s.rowOf(entry)
		if byOpened {
			listed.Stamp, listed.At = stampOpened, entry.CreatedAt
		}
		page.Rows = append(page.Rows, listed)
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

	// The periods to pick from are the years and the months the archive
	// holds a thread of.
	page.Opened = periodPicker{Label: openedPrefix + anyPeriod, Selected: inPeriod}
	if inPeriod {
		page.Opened.Label = openedPrefix + opened.Label
	}
	lifted := first
	lifted.Opened = ""
	page.Opened.Any = choice{Label: anyPeriod, URL: lifted.url()}
	years := s.summary(loaded).Years
	for index := len(years) - 1; index >= 0; index-- {
		held := years[index]
		if held.Pulls+held.Issues == 0 {
			continue
		}
		target := first
		target.Opened = strconv.Itoa(held.Year)
		picked := periodYear{Year: choice{Label: target.Opened, URL: target.url(), Selected: query.Opened == target.Opened}}
		for position, cell := range held.Months {
			month := time.Date(held.Year, time.Month(position+1), 1, 0, 0, 0, 0, time.UTC)
			option := choice{Label: month.Format(monthNameLayout)}
			if cell.Count() > 0 {
				target.Opened = month.Format(monthLayout)
				option.URL, option.Selected = target.url(), query.Opened == target.Opened
			}
			picked.Months = append(picked.Months, option)
		}
		page.Opened.Years = append(page.Opened.Years, picked)
	}

	// A label has no control, so the label is shown with a link that
	// removes the filter.
	if query.Label != "" {
		target := first
		target.Label = ""
		page.Active = append(page.Active, choice{Label: query.Label, URL: target.url()})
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
