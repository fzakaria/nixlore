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
// a label, and the month or the year a thread was opened in. The pull
// request of the fixtures carries the label and the issue does not, and
// both were opened in December 2026. A label in force is offered as a
// link that removes the filter.
func TestListingFilters(t *testing.T) {
	handler, _ := newSite(t, inboxImported)

	// A label keeps the threads that carry the label.
	_, _, labeled := get(t, handler, "/?label=6.topic%3A+python")
	if !strings.Contains(labeled, pullRow) || strings.Contains(labeled, issueRow) {
		t.Error("the label filter did not keep the pull request alone")
	}
	mustContain(t, labeled, `<a class="chip" href="/"`, "1 of 2 threads")

	// A month keeps the threads opened in the month, and a year the
	// threads opened in the year.
	for address, kept := range map[string]bool{
		"/?opened=2026-12": true,
		"/?opened=2026-11": false,
		"/?opened=2026":    true,
		"/?opened=2025":    false,
	} {
		_, _, body := get(t, handler, address)
		if strings.Contains(body, pullRow) != kept || strings.Contains(body, issueRow) != kept {
			t.Errorf("%s: the threads of December 2026 kept = %v, want %v", address, !kept, kept)
		}
	}

	// A period that is not a period is no filter.
	_, _, nonsense := get(t, handler, "/?opened=soon")
	mustContain(t, nonsense, pullRow, issueRow, "<summary>opened any time</summary>")
}

// TestListingPeriods checks the control that picks the period a thread
// was opened in. Every listing shows the control, with a link for each
// year and each month the archive holds a thread of, and the links keep
// the other filters. With a period in force the control names the period
// and offers the way back, and the rows give the day a thread was opened
// in place of the day of its last update.
func TestListingPeriods(t *testing.T) {
	handler, _ := newSite(t, inboxImported)

	// The plain listing offers the year and the month of the fixtures,
	// and no month without a thread.
	_, _, plain := get(t, handler, "/")
	mustContain(t, plain,
		"<summary>opened any time</summary>",
		`<a href="/?opened=2026">2026</a>`,
		`<a href="/?opened=2026-12">Dec</a>`,
		"<span>Nov</span>",
		"· updated <time>",
	)

	// The links of the control keep the other filters.
	_, _, pulls := get(t, handler, "/?kind=pulls")
	mustContain(t, pulls, `<a href="/?kind=pulls&amp;opened=2026-12">Dec</a>`)

	// A month in force.
	_, _, december := get(t, handler, "/?kind=pulls&opened=2026-12")
	mustContain(t, december,
		"<summary>opened Dec 2026</summary>",
		`<a class="any" href="/?kind=pulls">any time</a>`,
		`<a href="/?kind=pulls&amp;opened=2026-12" class="selected">Dec</a>`,
		"· opened <time>",
	)
	if strings.Contains(december, `class="chip"`) {
		t.Error("the period is also shown as a chip")
	}

	// A year in force.
	_, _, year := get(t, handler, "/?opened=2026")
	mustContain(t, year, "<summary>opened 2026</summary>", `<a href="/?opened=2026" class="selected">2026</a>`)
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

// TestAccountLookup checks the ways to an account's page that need no
// thread of the account on screen. An at sign and a login typed into the
// search box lead to the page, a search that names a login offers the
// page above its results, and the search box says that it takes a login.
func TestAccountLookup(t *testing.T) {
	handler, _ := newSite(t, inboxImported)

	// The search box takes "@login".
	for _, query := range []string{"%40alice", "+%40alice+"} {
		status, location, _ := get(t, handler, "/nixpkgs/?q="+query)
		if status != http.StatusFound || location != "/u/alice" {
			t.Errorf("q=%s: status %d, location %q", query, status, location)
		}
	}

	// An at sign in the middle of a search is part of the search.
	if status, _, _ := get(t, handler, "/nixpkgs/?q=f%3Aalice%40example.org"); status != http.StatusOK {
		t.Errorf("a search with an address in it: status %d", status)
	}

	// A search by login offers the account's page.
	_, _, results := get(t, handler, "/nixpkgs/?q=login%3Aalice+dfn%3Apkgs")
	mustContain(t, results, `<a href="/u/alice">The page of alice</a>`)
	_, _, other := get(t, handler, "/nixpkgs/?q=dfn%3Apkgs%2Fhello")
	if strings.Contains(other, "The page of") {
		t.Error("a search without a login offers an account's page")
	}

	// The search box says what it takes.
	mustContain(t, results, `placeholder="search, #number or @account"`)
}
