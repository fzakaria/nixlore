package web

import (
	"net/http"

	"github.com/fzakaria/nixlore/internal/catalog"
	"github.com/fzakaria/nixlore/internal/thread"
)

// loginValue is the name of the part of an account page's address that
// holds the login.
const loginValue = "login"

// personPage is the data of the page of a GitHub account.
type personPage struct {
	site

	// Login is the account as GitHub spells it, or as the address does
	// when the archive holds no thread the account opened.
	Login string

	// GitHubURL is the account's profile, WroteURL a search for every
	// message the account wrote, and FeedURL the feed of that search.
	GitHubURL string
	WroteURL  string
	FeedURL   string

	// Pulls and Issues count the threads the account opened.
	Pulls  int
	Issues int

	Listing listing
}

// person serves the page of a GitHub account: the threads the account
// opened, with the filters of every listing. An account that opened
// nothing still has a page, because the account may have written
// comments, which the search the page links to finds.
func (s *Server) person(writer http.ResponseWriter, request *http.Request) {
	loaded, err := s.catalog()
	if err != nil {
		http.Error(writer, "the catalog could not be read: "+err.Error(), http.StatusInternalServerError)
		return
	}
	// The address may spell the login in another case than GitHub does.
	// A thread the account opened has GitHub's spelling.
	name := request.PathValue(loginValue)
	if opened := loaded.List(catalog.Filter{Author: name}, catalog.OrderUpdated, 0, 1); len(opened) > 0 {
		name = opened[0].Author
	}
	wrote := s.searchURL("login:" + name)
	data := personPage{
		site:      s.site(""),
		Login:     name,
		GitHubURL: "https://github.com/" + name,
		WroteURL:  wrote,
		FeedURL:   wrote + "&" + formatParameter + "=" + atomFormat,
	}

	// The counts are of everything the account opened, whatever the
	// filters of the listing below them.
	author := catalog.Filter{Author: name}
	pulls, issues := author, author
	pulls.Kind, issues.Kind = thread.KindPullRequest, thread.KindIssue
	data.Pulls, data.Issues = loaded.Count(pulls), loaded.Count(issues)
	data.Listing = s.listing(loaded, request, personURL(name), author)
	s.render(writer, http.StatusOK, pagePerson, data)
}
