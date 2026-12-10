package web

import (
	"net/http"
	"strings"
	"testing"
)

// TestHelpPage checks the page that explains the search: it is one of the
// site's own pages, it names every prefix public-inbox offers for this
// inbox, each example is a link to a search of the site, and it points at
// public-inbox's own help for the rest.
func TestHelpPage(t *testing.T) {
	handler, _ := newSite(t, inboxImported)
	status, _, body := get(t, handler, "/help")
	if status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}

	// The prefixes are the ones public-inbox lists for this inbox.
	prefixes := []string{
		"dfn:", "dfa:", "dfb:", "dfhh:", "dfctx:", "dfpre:", "dfpost:", "dfblob:", "patchid:",
		"s:", "b:", "bs:", "nq:", "q:", "f:", "login:", "d:", "rt:",
		"t:", "c:", "tc:", "a:", "l:", "n:",
	}
	for _, prefix := range prefixes {
		if !strings.Contains(body, "<code>"+prefix+"</code>") {
			t.Errorf("the page does not explain %s", prefix)
		}
	}
	mustContain(t, body,
		`<a class="brand" href="/">`,
		`href="/nixpkgs/?q=dfn%3Apkgs%2Fby-name%2Fhe%2Fhello"`,
		// html/template writes the plus sign of an encoded space as &#43;.
		`href="/nixpkgs/?q=-login%3Ar-ryantm&#43;dfn%3Apkgs%2Fdevelopment%2Fpython-modules"`,
		`href="/lore/nixpkgs/_/text/help/"`,
		`href="/clone"`,
	)
}

// TestClonePage checks the page that explains how to take the archive
// away: its commands carry the address the visitor came by and the name of
// the list, and it points at public-inbox's own mirroring page. The
// request of the tests is for example.com over plain HTTP.
func TestClonePage(t *testing.T) {
	handler, _ := newSite(t, inboxImported)
	status, _, body := get(t, handler, "/clone")
	if status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
	mustContain(t, body,
		`<a class="brand" href="/">`,
		"b4 am http://example.com/nixpkgs/",
		"lei q -o ~/mail/hello -O http://example.com/nixpkgs/ dfn:pkgs/by-name/he/hello",
		"public-inbox-clone http://example.com/nixpkgs/",
		"git clone --mirror http://example.com/nixpkgs/0",
		`href="/nixpkgs/new.atom"`,
		`href="/lore/nixpkgs/_/text/mirror/"`,
		`href="/help"`,
	)
}

// TestFooterGuides checks that the footer of a page leads to the site's
// own help and clone pages, not to public-inbox's.
func TestFooterGuides(t *testing.T) {
	handler, _ := newSite(t, inboxImported)
	_, _, body := get(t, handler, "/")
	mustContain(t, body, `<a href="/help">search help</a>`, `<a href="/clone">clone the archive</a>`)
}
