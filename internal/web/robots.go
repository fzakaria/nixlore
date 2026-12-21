package web

import (
	"io"
	"net/http"
)

const (
	// robotsPath is where a crawler looks for what the site asks crawlers
	// to leave alone.
	robotsPath = "/robots.txt"

	// robotsContentType is the type of the answer at robotsPath.
	robotsContentType = "text/plain; charset=utf-8"

	// robotsEveryCrawler opens the rules for every crawler.
	robotsEveryCrawler = "User-agent: *\n"

	// robotsDisallow opens a line that names what crawlers stay away from.
	robotsDisallow = "Disallow: "

	// robotsAnyQuery matches, after a prefix, every address with a query.
	robotsAnyQuery = "*?"
)

// robotsRules is the answer at robotsPath, the same for every crawler.
//
// public-inbox's interface under lorePrefix shows every message a second
// time, and a page of that interface costs public-inbox more than a page
// of the site costs the site. The threads an account opened can be
// filtered and sorted in more combinations than a crawler should walk;
// the page of the account without a query stays open to crawlers.
const robotsRules = robotsEveryCrawler +
	robotsDisallow + lorePrefix + "/\n" +
	robotsDisallow + personPrefix + robotsAnyQuery + "\n"

// robots serves robotsRules. Only a crawler that keeps to such rules is
// kept away by them; Anubis in front of the site handles the others.
func (s *Server) robots(writer http.ResponseWriter, _ *http.Request) {
	writer.Header().Set("Content-Type", robotsContentType)
	_, _ = io.WriteString(writer, robotsRules)
}
