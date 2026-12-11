package web

import (
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	// searchTimeout bounds the wait for public-inbox's answer.
	searchTimeout = 30 * time.Second

	// searchBodyLimit bounds how much of a feed is read. A feed of a
	// page of results with their bodies is a few megabytes at most.
	searchBodyLimit = 32 * 1024 * 1024

	// asciiCharset is the encoding public-inbox declares for its feeds.
	asciiCharset = "us-ascii"
)

// atomFeed is the feed public-inbox answers a search with.
type atomFeed struct {
	Entries []atomEntry `xml:"entry"`
}

// atomEntry is one message of the feed.
type atomEntry struct {
	Title   string    `xml:"title"`
	Updated time.Time `xml:"updated"`
	Author  struct {
		Name string `xml:"name"`
	} `xml:"author"`
	Links []struct {
		Rel  string `xml:"rel,attr"`
		Href string `xml:"href,attr"`
	} `xml:"link"`
}

// hit is one message a search found.
type hit struct {
	Subject string
	Author  string
	At      time.Time
	URL     string
}

// hitGroup is the hits of one thread, under what the catalog knows of the
// thread.
type hitGroup struct {
	Number int
	Path   string

	// Row is set when the catalog knows the thread.
	Row   row
	Known bool
	Hits  []hit
}

// loginTerm finds the login a search asks for with the login: prefix.
var loginTerm = regexp.MustCompile(`(?:^|\s)login:([A-Za-z0-9-]+(?:\[bot\])?)`)

// searchPage is the data of the page of search results.
type searchPage struct {
	site
	Groups []hitGroup
	Count  int

	// LoreURL is the same search in public-inbox's own interface, which
	// has the orderings, the paging and the downloads.
	LoreURL string

	// FeedURL is the search as an Atom feed, for a feed reader to
	// follow. Origin is the scheme and host of the site, for the
	// command that follows the search with lei.
	FeedURL string
	Origin  string

	// Account is the login the search names with the login: prefix, if
	// any, and AccountURL the page of that account.
	Account    string
	AccountURL string
}

// search serves the results of a search. public-inbox does the searching.
// Its Atom feed of results is grouped by thread and shown with what the
// catalog knows of each thread.
func (s *Server) search(writer http.ResponseWriter, request *http.Request, query string) {
	values := url.Values{queryParameter: {query}}
	data := searchPage{
		site:    s.site(query),
		LoreURL: lorePrefix + "/" + s.List.Name + "/?" + values.Encode(),
		Origin:  origin(request),
	}
	if named := loginTerm.FindStringSubmatch(query); named != nil {
		data.Account, data.AccountURL = named[1], personURL(named[1])
	}
	values.Set(formatParameter, atomFormat)
	data.FeedURL = "/" + s.List.Name + "/?" + values.Encode()

	entries, err := s.searchUpstream(request, query)
	if err != nil {
		http.Error(writer, "the search failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	loaded, err := s.catalog()
	if err != nil {
		http.Error(writer, "the catalog could not be read: "+err.Error(), http.StatusInternalServerError)
		return
	}

	// Hits are grouped by thread, in the order the threads first appear.
	position := map[int]int{}
	for _, entry := range entries {
		id, ok := entryMessageID(entry)
		if !ok {
			continue
		}
		ref, ours := s.List.ParseID(id)
		if !ours {
			continue
		}

		index, seen := position[ref.Number]
		if !seen {
			group := hitGroup{Number: ref.Number, Path: s.threadPath(ref.Number)}
			if known, ok := loaded.Get(ref.Number); ok {
				group.Row, group.Known = s.rowOf(known), true
			}
			data.Groups = append(data.Groups, group)
			index = len(data.Groups) - 1
			position[ref.Number] = index
		}

		target := s.threadPath(ref.Number)
		if fragment := anchor(id); fragment != "" {
			target += "#" + fragment
		}
		data.Groups[index].Hits = append(data.Groups[index].Hits, hit{
			Subject: entry.Title,
			Author:  entry.Author.Name,
			At:      entry.Updated,
			URL:     target,
		})
		data.Count++
	}
	s.render(writer, http.StatusOK, pageSearch, data)
}

// searchUpstream asks public-inbox for the Atom feed of a search. No
// result at all is a 404 there, and an empty list here.
func (s *Server) searchUpstream(request *http.Request, query string) ([]atomEntry, error) {
	// The address of the feed at public-inbox.
	target := *s.Upstream
	target.Path = strings.TrimSuffix(target.Path, "/") + "/" + s.List.Name + "/"
	target.RawQuery = url.Values{queryParameter: {query}, formatParameter: {atomFormat}}.Encode()

	upstream, err := http.NewRequestWithContext(request.Context(), http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, err
	}
	response, err := s.client.Do(upstream)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("public-inbox answered %s", response.Status)
	}

	// public-inbox declares its feeds as US-ASCII and writes everything
	// else as character references, so the bytes can be read as they are.
	decoder := xml.NewDecoder(io.LimitReader(response.Body, searchBodyLimit))
	decoder.CharsetReader = func(charset string, input io.Reader) (io.Reader, error) {
		if !strings.EqualFold(charset, asciiCharset) {
			return nil, fmt.Errorf("the feed is in %q, which is not expected", charset)
		}
		return input, nil
	}

	var feed atomFeed
	if err := decoder.Decode(&feed); err != nil {
		return nil, fmt.Errorf("read the feed of results: %w", err)
	}
	return feed.Entries, nil
}

// entryMessageID works out the Message-ID of a feed entry from its link,
// which is the address of the message: .../<list>/<message id>/
func entryMessageID(entry atomEntry) (string, bool) {
	for _, link := range entry.Links {
		// The link without a relation is the message. The others point
		// at what the message replies to.
		if link.Rel != "" {
			continue
		}
		parsed, err := url.Parse(link.Href)
		if err != nil {
			continue
		}
		segments := strings.Split(strings.Trim(parsed.Path, "/"), "/")
		last := segments[len(segments)-1]
		if last == "" {
			continue
		}
		return "<" + last + ">", true
	}
	return "", false
}

// origin is the scheme and host a visitor reached the site under. The
// proxy in front of the site says which scheme the visitor used.
func origin(request *http.Request) string {
	scheme := request.Header.Get(forwardedProtoHeader)
	if scheme == "" {
		scheme = "http"
	}
	return scheme + "://" + request.Host
}
