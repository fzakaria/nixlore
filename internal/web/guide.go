package web

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/fzakaria/nixlore/internal/catalog"
	"github.com/fzakaria/nixlore/internal/thread"
)

const (
	// helpPath and clonePath are the addresses of the two guides.
	helpPath  = "/help"
	clonePath = "/clone"

	// fallbackThread is the thread the commands of the clone page name
	// when the archive holds no pull request to name.
	fallbackThread = 1
)

// field is one search prefix as the help page explains the prefix.
type field struct {
	// Prefix is the prefix as typed, colon included.
	Prefix string

	// Meaning says what the prefix matches, in the words of GitHub.
	Meaning string

	// Example is a search that uses the prefix, or empty.
	Example string

	// URL is the address of the example search on the site.
	URL string
}

// fieldGroup is a titled group of prefixes that answer one kind of
// question.
type fieldGroup struct {
	Anchor string
	Title  string
	Lead   string
	Fields []field
}

// recipe is a search that combines prefixes, with what the search finds.
type recipe struct {
	Finds string
	Query string
	URL   string
}

// helpPage is the data of the search help page.
type helpPage struct {
	site
	Groups  []fieldGroup
	Recipes []recipe

	// Unused are the prefixes that work but find nothing of interest
	// in this archive.
	Unused []field

	// FeedURL is the Atom feed of an example search, and FeedQuery is
	// the search.
	FeedQuery string
	FeedURL   string
}

// fieldGroups are the prefixes public-inbox offers for the inbox, grouped
// by what a reader is looking for. The examples are searches of nixpkgs
// that returned results when the page was written.
var fieldGroups = []fieldGroup{
	{
		Anchor: "changes",
		Title:  "Files and changes",
		Lead:   "These read the patches of pull requests, line by line. GitHub's own search cannot look inside a diff.",
		Fields: []field{
			{Prefix: "dfn:", Meaning: "A file that a patch touches, by its path or a part of the path.", Example: "dfn:pkgs/by-name/he/hello"},
			{Prefix: "dfb:", Meaning: "Text on a line that a patch adds.", Example: "dfb:pnpm_10"},
			{Prefix: "dfa:", Meaning: "Text on a line that a patch removes. With dfb:, a patch that swaps one thing for another.", Example: "dfa:fetchFromGitHub dfb:fetchFromGitea"},
			{Prefix: "dfhh:", Meaning: "The text git prints after @@ at the top of a hunk, which is often the enclosing attribute or function.", Example: "dfhh:buildPythonPackage"},
			{Prefix: "dfctx:", Meaning: "An unchanged line next to a change.", Example: "dfctx:meta.mainProgram"},
			{Prefix: "dfpre:", Meaning: "The git blob ID of a file before a change, from the index line of a patch."},
			{Prefix: "dfpost:", Meaning: "The git blob ID of a file after a change."},
			{Prefix: "dfblob:", Meaning: "A git blob ID on either side of a change: every patch that started from or produced one version of a file.", Example: "dfblob:28f453e4daaa"},
			{Prefix: "patchid:", Meaning: "The output of git patch-id --stable, which finds a patch that was sent again unchanged, such as a backport."},
		},
	},
	{
		Anchor: "text",
		Title:  "Titles and text",
		Lead:   "A word without a prefix matches a title or a body. These narrow that down.",
		Fields: []field{
			{Prefix: "s:", Meaning: "The title of an issue or pull request, and on a patch the first line of the commit message.", Example: `s:"init at"`},
			{Prefix: "b:", Meaning: "The body: a description, a comment, a review or a commit message.", Example: `b:"segmentation fault"`},
			{Prefix: "bs:", Meaning: "The title and the body together.", Example: "bs:darwin"},
			{Prefix: "nq:", Meaning: "What someone wrote, leaving out the text they quoted from an earlier message.", Example: `nq:"works for me"`},
			{Prefix: "q:", Meaning: "Quoted text only.", Example: `q:"needs a rebase"`},
		},
	},
	{
		Anchor: "people",
		Title:  "People",
		Lead:   "Every message carries the GitHub account that wrote the message.",
		Fields: []field{
			{Prefix: "@", Meaning: "Not a search: an at sign and an account name in the search box open the account's page, which lists the threads the account opened.", Example: "@r-ryantm"},
			{Prefix: "login:", Meaning: "A GitHub account, exactly: the author of an issue, pull request, comment, review or commit.", Example: "login:r-ryantm"},
			{Prefix: "f:", Meaning: "The From line. On a patch the From line is the commit's author, so f: also finds a name that is not an account name.", Example: "f:kirillrdy"},
		},
	},
	{
		Anchor: "dates",
		Title:  "Dates",
		Lead:   "A date is a range with two dots. Either end may be left open, and the words git understands for dates work.",
		Fields: []field{
			{Prefix: "d:", Meaning: "When a message was written on GitHub.", Example: "d:last.week.."},
			{Prefix: "rt:", Meaning: "When a message was received. Messages here are not received by mail, so d: is the one to use."},
		},
	},
}

// unusedFields are the prefixes that match headers every message of the
// archive shares.
var unusedFields = []field{
	{Prefix: "t:", Meaning: "the To line"},
	{Prefix: "c:", Meaning: "the Cc line"},
	{Prefix: "tc:", Meaning: "To and Cc"},
	{Prefix: "a:", Meaning: "To, Cc and From"},
	{Prefix: "l:", Meaning: "the List-Id"},
	{Prefix: "n:", Meaning: "the name of an attachment"},
}

// recipes are searches that combine prefixes.
var recipes = []recipe{
	{Finds: "Two terms side by side must both match: the update bot's pull requests for Firefox.", Query: "login:r-ryantm s:firefox"},
	{Finds: "A minus leaves matches out: changes to Python packages that the update bot did not make.", Query: "-login:r-ryantm dfn:pkgs/development/python-modules"},
	{Finds: "OR takes either side.", Query: "s:firefox OR s:thunderbird"},
	{Finds: "Quotes hold a phrase together.", Query: `s:"mark as broken" -s:darwin`},
	{Finds: "A star ends a word early.", Query: "s:fire*"},
	{Finds: "Changes to NixOS modules in the last week.", Query: "dfn:nixos/modules d:last.week.."},
	{Finds: "A month of one topic.", Query: "d:2026-11-01..2026-11-30 s:staging-next"},
}

// feedExample is the search whose Atom feed the help page links to.
const feedExample = "dfn:pkgs/by-name/he/hello"

// searchURL returns the address of a search of the list on the site.
func (s *Server) searchURL(query string) string {
	values := url.Values{queryParameter: {query}}
	return "/" + s.List.Name + "/?" + values.Encode()
}

// help serves the page that explains the search.
func (s *Server) help(writer http.ResponseWriter, request *http.Request) {
	data := helpPage{site: s.site(""), Unused: unusedFields, FeedQuery: feedExample}
	data.FeedURL = s.searchURL(feedExample) + "&" + formatParameter + "=" + atomFormat

	// Each example becomes a link to the search the example names.
	for _, group := range fieldGroups {
		linked := group
		linked.Fields = make([]field, 0, len(group.Fields))
		for _, entry := range group.Fields {
			if entry.Example != "" {
				entry.URL = s.searchURL(entry.Example)
			}
			linked.Fields = append(linked.Fields, entry)
		}
		data.Groups = append(data.Groups, linked)
	}
	for _, entry := range recipes {
		entry.URL = s.searchURL(entry.Query)
		data.Recipes = append(data.Recipes, entry)
	}
	s.render(writer, http.StatusOK, pageHelp, data)
}

// clonePage is the data of the page that explains how to take the archive
// away.
type clonePage struct {
	site

	// Inbox is the address of the list at public-inbox, with the scheme
	// and host the visitor came by and a slash at the end.
	Inbox string

	// Message is the address of an example thread's first message.
	Message string

	// Number is the number of the example thread.
	Number int

	// Mirror is the address of the first part's repository at the
	// mirror the clones come from, or empty while nothing is mirrored.
	Mirror string
}

// clone serves the page that explains how to take the archive away.
func (s *Server) clone(writer http.ResponseWriter, request *http.Request) {
	data := clonePage{site: s.site(""), Number: s.exampleThread()}
	data.Inbox = origin(request) + "/" + s.List.Name + "/"
	data.Message = data.Inbox + strings.Trim(s.List.ThreadID(data.Number), "<>")
	data.Mirror, _ = s.mirrorOf(firstPart)
	s.render(writer, http.StatusOK, pageClone, data)
}

// exampleThread returns the number of a thread that the archive holds, for
// commands that need one to show: the most recently updated merged pull
// request, which has a patch to apply.
func (s *Server) exampleThread() int {
	known, err := s.catalog()
	if err != nil {
		return fallbackThread
	}
	merged := catalog.Filter{Kind: thread.KindPullRequest, State: thread.StateMerged}
	for _, filter := range []catalog.Filter{merged, {Kind: thread.KindPullRequest}} {
		if recent := known.Recent(filter, 0, 1); len(recent) > 0 {
			return recent[0].Number
		}
	}
	return fallbackThread
}
