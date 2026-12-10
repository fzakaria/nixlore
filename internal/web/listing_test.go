package web

import (
	"net/http"
	"strings"
	"testing"
)

// The rows of the two fixtures, as a listing writes their numbers.
const (
	pullRow  = `<span class="number">#4242</span>`
	issueRow = `<span class="number">#17</span>`
)

// TestListingFilters checks the filters a listing takes from its address:
// a label and the month a thread was opened in. The pull request of the
// fixtures carries the label and the issue does not, and both were opened
// in December 2026. A filter in force is offered as a link that removes
// the filter.
func TestListingFilters(t *testing.T) {
	handler, _ := newSite(t, inboxImported)

	// A label keeps the threads that carry the label.
	_, _, labeled := get(t, handler, "/?label=6.topic%3A+python")
	if !strings.Contains(labeled, pullRow) || strings.Contains(labeled, issueRow) {
		t.Error("the label filter did not keep the pull request alone")
	}
	mustContain(t, labeled, `<a class="chip" href="/"`, "1 of 2 threads")

	// A month keeps the threads opened in the month.
	_, _, december := get(t, handler, "/?month=2026-12")
	mustContain(t, december, pullRow, issueRow, "opened 2026-12")
	_, _, november := get(t, handler, "/?month=2026-11")
	if strings.Contains(november, pullRow) || strings.Contains(november, issueRow) {
		t.Error("the month filter kept a thread of another month")
	}

	// A month that is not a month is no filter.
	_, _, nonsense := get(t, handler, "/?month=soon")
	mustContain(t, nonsense, pullRow, issueRow)
}

// TestListingOrder checks that a listing can be put in another order: the
// pull request of the fixtures was updated last and has the higher number,
// so the pull request is first by default and the issue is first when the
// oldest thread is asked for first. The other filters keep the order.
func TestListingOrder(t *testing.T) {
	handler, _ := newSite(t, inboxImported)
	_, _, byUpdate := get(t, handler, "/")
	if strings.Index(byUpdate, pullRow) > strings.Index(byUpdate, issueRow) {
		t.Error("the thread updated last is not first")
	}
	_, _, oldest := get(t, handler, "/?sort=oldest")
	if strings.Index(oldest, issueRow) > strings.Index(oldest, pullRow) {
		t.Error("the oldest thread is not first")
	}
	mustContain(t, oldest, `href="/?kind=pulls&amp;sort=oldest"`)
}

// TestRowLinks checks that a row of a listing leads on: the author to the
// author's page on the site, and each label to the threads with the label.
func TestRowLinks(t *testing.T) {
	handler, _ := newSite(t, inboxImported)
	_, _, body := get(t, handler, "/")
	mustContain(t, body,
		`<a href="/u/alice">alice</a>`,
		// html/template writes the plus sign of an encoded space as &#43;.
		`<a class="label" href="/?label=6.topic%3A&#43;python">6.topic: python</a>`,
	)
}

// TestPersonPage checks the page of an account: the threads the account
// opened and no others, how many there are of each kind, and the ways out
// to GitHub and to a search for everything the account wrote. The login
// in the address is matched without regard to case, as GitHub matches it.
func TestPersonPage(t *testing.T) {
	handler, _ := newSite(t, inboxImported)
	for _, path := range []string{"/u/alice", "/u/ALICE"} {
		status, _, body := get(t, handler, path)
		if status != http.StatusOK {
			t.Fatalf("%s: status = %d", path, status)
		}
		if !strings.Contains(body, pullRow) || strings.Contains(body, issueRow) {
			t.Errorf("%s does not list the threads of alice alone", path)
		}
		mustContain(t, body,
			`href="https://github.com/alice"`,
			`href="/nixpkgs/?q=login%3Aalice"`,
			"1 pull request",
			"no issues",
		)
	}

	// The filters of a person's listing stay on the person's page.
	_, _, body := get(t, handler, "/u/alice")
	mustContain(t, body, `href="/u/alice?state=merged"`)
}

// TestPersonUnknown checks that the page of an account that opened
// nothing still answers, and says so: the account may have written
// comments, which the search finds.
func TestPersonUnknown(t *testing.T) {
	handler, _ := newSite(t, inboxImported)
	status, _, body := get(t, handler, "/u/nobody")
	if status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
	mustContain(t, body, "opened no thread", `href="/nixpkgs/?q=login%3Anobody"`)
}
