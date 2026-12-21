package web

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fzakaria/nixlore/internal/catalog"
	"github.com/fzakaria/nixlore/internal/github"
	"github.com/fzakaria/nixlore/internal/mail"
	"github.com/fzakaria/nixlore/internal/patch"
	"github.com/fzakaria/nixlore/internal/spool"
	"github.com/fzakaria/nixlore/internal/thread"
)

// upstream stands in for public-inbox-httpd. It remembers the requests it
// got and answers a search for its Atom feed with one hit.
type upstream struct {
	server *httptest.Server

	mutex    sync.Mutex
	requests []string

	// mboxes are the gzipped thread mboxes the stand-in serves, by path.
	mboxes map[string][]byte
}

// mboxSeparator is the line public-inbox opens every message of an mbox
// with.
const mboxSeparator = "From mboxrd@z Thu Jan  1 00:00:00 1970\n"

// addThread gives the stand-in the mbox of a thread: the messages the
// converter makes of the thread, in the mboxrd format public-inbox
// writes, gzipped.
func (u *upstream) addThread(t *testing.T, list mail.List, decoded *thread.Thread) {
	t.Helper()
	messages, err := mail.Converter{List: list, Patches: patches{}}.Convert(decoded)
	if err != nil {
		t.Fatal(err)
	}

	var packed bytes.Buffer
	zipper := gzip.NewWriter(&packed)
	for _, message := range messages {
		// mboxrd quotes every body line that looks like a separator.
		rendered := string(message.Render(list))
		rendered = strings.ReplaceAll(rendered, "\nFrom ", "\n>From ")
		_, _ = io.WriteString(zipper, mboxSeparator+rendered+"\n")
	}
	if err := zipper.Close(); err != nil {
		t.Fatal(err)
	}
	root := strings.Trim(list.ThreadID(decoded.Number), "<>")
	u.mboxes["/"+list.Name+"/"+root+"/t.mbox.gz"] = packed.Bytes()
}

// atomHit is a search result feed with one entry, the first patch of
// pull request 4242. public-inbox declares its feeds as US-ASCII.
const atomHit = `<?xml version="1.0" encoding="us-ascii"?>
<feed xmlns="http://www.w3.org/2005/Atom"><title>results</title>
<entry><author><name>Alice Example</name></author>
<title>[PATCH 1/2] hello: 2.12 -&gt; 2.13</title><updated>2026-12-09T10:00:01Z</updated>
<link href="http://inbox.example/nixpkgs/4242.patch.111111111111@nixpkgs.nixlore.dev/"/>
</entry></feed>`

// newUpstream starts the stand-in.
func newUpstream(t *testing.T) *upstream {
	t.Helper()
	fake := &upstream{mboxes: map[string][]byte{}}
	fake.server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		fake.mutex.Lock()
		fake.requests = append(fake.requests, request.URL.RequestURI())
		fake.mutex.Unlock()

		// A search for nothing is a 404, as public-inbox answers it.
		query := request.URL.Query()
		if query.Get("x") == "A" && query.Get("q") == "nothing" {
			http.NotFound(writer, request)
			return
		}
		if query.Get("x") == "A" {
			_, _ = io.WriteString(writer, atomHit)
			return
		}

		// The mbox of a thread the stand-in was given.
		if mbox, ok := fake.mboxes[request.URL.Path]; ok {
			_, _ = writer.Write(mbox)
			return
		}
		if strings.HasSuffix(request.URL.Path, "/t.mbox.gz") {
			http.NotFound(writer, request)
			return
		}
		_, _ = io.WriteString(writer, "upstream answered "+request.URL.Path)
	}))
	t.Cleanup(fake.server.Close)
	return fake
}

// saw says whether the stand-in got a request for the URI.
func (u *upstream) saw(uri string) bool {
	u.mutex.Lock()
	defer u.mutex.Unlock()
	for _, request := range u.requests {
		if request == uri {
			return true
		}
	}
	return false
}

// patches serves one patch, for the first commit of the fixture.
type patches struct{}

func (patches) Patch(oid string) (*patch.Patch, error) {
	if !strings.HasPrefix(oid, "1111") {
		return nil, patch.ErrMissing
	}
	return &patch.Patch{
		OID:     oid,
		Author:  patch.Author{Name: "Alice Example", Email: "alice@example.org"},
		Subject: "hello: 2.12 -> 2.13",
		Body:    "From here on hello is newer.\n\n" + patchBody,
		Paths:   []string{"pkgs/hello/default.nix", "pkgs/hello/extra.nix"},
	}, nil
}

// syncedAt is when the spool of the site under test was last synced.
var syncedAt = time.Date(2026, 12, 9, 21, 44, 0, 0, time.UTC)

// testNow is the clock of the site under test: three minutes after the
// last sync started.
func testNow() time.Time {
	return syncedAt.Add(3 * time.Minute)
}

// testList is the list of the site under test.
var testList = mail.List{Name: "nixpkgs", Domain: "nixlore.dev"}

// inboxContent says whether the stand-in for public-inbox holds the
// threads of the spool.
type inboxContent int

const (
	inboxImported inboxContent = iota
	inboxEmpty
)

// testBuild is the build the site of the tests is configured with.
const testBuild = "/nix/store/00000000000000000000000000000000-nixlore-0.1.0"

// newSite builds a site over a spool that holds the pull request and the
// issue of internal/github/testdata, and returns the site's handler with
// the stand-in for public-inbox behind it. With inboxImported the
// stand-in serves the mbox of each thread.
func newSite(t *testing.T, content inboxContent) (http.Handler, *upstream) {
	t.Helper()
	return newSiteFrom(t, content, func(raw []byte) []byte { return raw })
}

// newSiteFrom is newSite with a say in the fixtures: edit gets the JSON of
// each thread as GitHub answered and returns what the spool stores.
func newSiteFrom(t *testing.T, content inboxContent, edit func(raw []byte) []byte) (http.Handler, *upstream) {
	t.Helper()
	return newSiteWith(t, content, edit, func(*Config) {})
}

// newSiteWith is newSiteFrom with a say in the site's configuration:
// adjust gets the configuration of the tests before the site is built.
func newSiteWith(t *testing.T, content inboxContent, edit func(raw []byte) []byte, adjust func(config *Config)) (http.Handler, *upstream) {
	t.Helper()
	store, err := spool.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	fake := newUpstream(t)

	// Store the fixtures the way "nixlore fetch" does.
	for _, name := range []string{"pull.json", "issue.json"} {
		raw, err := os.ReadFile(filepath.Join("..", "github", "testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		raw = edit(raw)
		decoded, err := github.Decode("NixOS", "nixpkgs", raw)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Put(decoded.Number, raw); err != nil {
			t.Fatal(err)
		}
		if err := catalog.Append(store.Path(catalog.FileName), catalog.FromThread(decoded)); err != nil {
			t.Fatal(err)
		}
		if content == inboxImported {
			fake.addThread(t, testList, decoded)
		}
	}

	target, err := url.Parse(fake.server.URL)
	if err != nil {
		t.Fatal(err)
	}
	// The last sync started three minutes before the site's clock.
	if err := store.SetWatermark(syncedAt); err != nil {
		t.Fatal(err)
	}
	config := Config{
		Now:      testNow,
		List:     testList,
		Owner:    "NixOS",
		Repo:     "nixpkgs",
		Spool:    store,
		Upstream: target,
		Build:    testBuild,
	}
	adjust(&config)
	site, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	return site.Handler(), fake
}

// browserAccept is the Accept header of a browser that asks for a page.
const browserAccept = "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"

// get asks the handler for a path the way a browser does, and returns the
// status, the Location header and the body.
func get(t *testing.T, handler http.Handler, path string) (int, string, string) {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, path, nil)
	request.Header.Set("Accept", browserAccept)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder.Code, recorder.Header().Get("Location"), recorder.Body.String()
}

// mustContain fails the test for every wanted text the body lacks.
func mustContain(t *testing.T, body string, wanted ...string) {
	t.Helper()
	for _, text := range wanted {
		if !strings.Contains(body, text) {
			t.Errorf("page lacks %q", text)
		}
	}
}

// TestThreadPage checks the page of a pull request: its title, state and
// author, GitHub's rendering of each body, the patch with classed diff
// lines, the links back to GitHub, and an anchor per message. It renders
// the pull request of the fixture, whose patches the site reads from the
// thread's mbox at the stand-in for public-inbox.
func TestThreadPage(t *testing.T) {
	handler, _ := newSite(t, inboxImported)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/nixpkgs/4242", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", recorder.Code, recorder.Body.String())
	}
	body := recorder.Body.String()

	mustContain(t, body,
		// The head of the page.
		"hello: 2.12 -&gt; 2.13",
		`class="state merged"`,
		`href="/u/alice"`,
		`href="https://github.com/NixOS/nixpkgs/pull/4242"`,
		"6.topic: python",

		// The bodies as GitHub rendered them, not escaped again.
		"<p>Bumps hello.</p>",
		"<p>Builds for me.</p>",
		"<p>Why not finalAttrs?</p>",

		// The patch of the first commit, with the line of its message
		// that the mbox had to quote, and a notice for the second.
		`id="patch.111111111111"`,
		`<pre class="message">From here on hello is newer.`,
		`<span class="del">-  version = &#34;2.12&#34;;</span>`,
		// html/template writes "+" as a character reference.
		`<span class="add">&#43;  version = &#34;2.13&#34;;</span>`,
		"is not available",

		// One anchor per message, named like the Message-ID.
		`id="c4900000001"`,
		`id="r700"`,
		`id="rc800"`,

		// The merge, and the way to the thread as mail.
		"merged into",
		`href="/nixpkgs/4242@nixpkgs.nixlore.dev/t.mbox.gz"`,
	)

	// A deleted account is shown as GitHub's ghost.
	mustContain(t, body, `href="/u/ghost"`)

	// No script may run on a page that shows HTML from elsewhere.
	policy := recorder.Header().Get("Content-Security-Policy")
	if !strings.Contains(policy, "default-src 'none'") || strings.Contains(policy, "script-src") {
		t.Errorf("content security policy = %q", policy)
	}
}

// TestThreadBeforeImport checks the page of a pull request the spool
// holds and public-inbox does not yet: the page still renders, and every
// commit says its patch is not in the archive. The stand-in has no mbox.
func TestThreadBeforeImport(t *testing.T) {
	handler, _ := newSite(t, inboxEmpty)
	status, _, body := get(t, handler, "/nixpkgs/4242")
	if status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
	mustContain(t, body, `id="patch.111111111111"`, "not in the archive yet", "<p>Bumps hello.</p>")
	if strings.Contains(body, `class="file"`) {
		t.Error("the page shows a diff public-inbox never served")
	}
}

// TestThreadMissing checks that a number the spool does not hold is a 404
// that still points at GitHub.
func TestThreadMissing(t *testing.T) {
	handler, _ := newSite(t, inboxImported)
	status, _, body := get(t, handler, "/nixpkgs/999")
	if status != http.StatusNotFound {
		t.Errorf("status = %d", status)
	}
	mustContain(t, body, "https://github.com/NixOS/nixpkgs/issues/999")
}

// TestMessageRedirect checks that the address public-inbox gives a message
// leads to that message on the thread's page, and that the forms of the
// address that are not pages still reach public-inbox.
func TestMessageRedirect(t *testing.T) {
	handler, fake := newSite(t, inboxImported)
	const message = "/nixpkgs/4242.c4900000001@nixpkgs.nixlore.dev/"

	// The message itself, and the two thread views of it.
	for _, path := range []string{message, message + "T/", message + "t/"} {
		status, location, _ := get(t, handler, path)
		if status != http.StatusFound || location != "/nixpkgs/4242#c4900000001" {
			t.Errorf("%s: status %d, location %q", path, status, location)
		}
	}

	// The root message leads to the top of the page.
	if _, location, _ := get(t, handler, "/nixpkgs/4242@nixpkgs.nixlore.dev/"); location != "/nixpkgs/4242" {
		t.Errorf("root message leads to %q", location)
	}

	// The raw message is public-inbox's to serve.
	status, _, body := get(t, handler, message+"raw")
	if status != http.StatusOK || !strings.Contains(body, "upstream answered") || !fake.saw(message+"raw") {
		t.Errorf("raw: status %d, body %q", status, body)
	}
}

// TestMessageForTools checks that a program asking for the address of a
// message gets public-inbox's answer and no redirect. b4 sends a HEAD
// request there and builds the address of the thread's mbox from the
// answer, and a redirect to a page sends b4 astray. The test asks as b4
// does, and as curl does.
func TestMessageForTools(t *testing.T) {
	handler, fake := newSite(t, inboxImported)
	const message = "/nixpkgs/4242@nixpkgs.nixlore.dev/"

	for _, method := range []string{http.MethodHead, http.MethodGet} {
		request := httptest.NewRequest(method, message, nil)
		request.Header.Set("Accept", "*/*")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK {
			t.Errorf("%s: status = %d, location %q", method, recorder.Code, recorder.Header().Get("Location"))
		}
	}
	if !fake.saw(message) {
		t.Error("public-inbox was not asked for the message")
	}
}

// TestSearch checks that a search asks public-inbox for its Atom feed and
// shows each hit under its thread, with the thread's title and state from
// the catalog and a link to the message on the thread's page.
func TestSearch(t *testing.T) {
	handler, fake := newSite(t, inboxImported)
	status, _, body := get(t, handler, "/nixpkgs/?q=dfn%3Apkgs%2Fhello")
	if status != http.StatusOK {
		t.Fatalf("status = %d: %s", status, body)
	}
	if !fake.saw("/nixpkgs/?q=dfn%3Apkgs%2Fhello&x=A") {
		t.Errorf("public-inbox was asked %v", fake.requests)
	}
	mustContain(t, body,
		`value="dfn:pkgs/hello"`,
		`href="/nixpkgs/4242"`,
		`class="state merged"`,
		`href="/nixpkgs/4242#patch.111111111111"`,
		"[PATCH 1/2] hello: 2.12 -&gt; 2.13",
	)

	// A search with no hit is a page that says so, not an error.
	status, _, body = get(t, handler, "/nixpkgs/?q=nothing")
	if status != http.StatusOK {
		t.Errorf("no results: status = %d", status)
	}
	mustContain(t, body, "No messages match")
}

// TestSyncedStamp checks that every page says once when the archive was
// last synced with GitHub: as an age in the bar at the top, with the
// instant as the text a pointer shows over the age. The spool's watermark
// is three minutes older than the site's clock.
func TestSyncedStamp(t *testing.T) {
	handler, _ := newSite(t, inboxImported)
	const stamp = `<span class="synced" title="2026-12-09 21:44 UTC">synced 3 minutes ago</span>`
	for _, path := range []string{"/", "/nixpkgs/4242", "/nixpkgs/?q=hello", "/nixpkgs/999"} {
		_, _, body := get(t, handler, path)
		if !strings.Contains(body, stamp) {
			t.Errorf("%s does not say when the archive was synced", path)
		}
		if strings.Contains(body, "Last synced") {
			t.Errorf("%s says a second time when the archive was synced", path)
		}
	}
}

// TestBuildStamp checks that the footer names the build of the site in a
// paragraph of its own. A build is named by a store path, which is too
// long to share a line with other text on a phone. The site here is
// configured with a store path as its build.
func TestBuildStamp(t *testing.T) {
	handler, _ := newSite(t, inboxImported)
	_, _, body := get(t, handler, "/")
	if !strings.Contains(body, `<p class="build"><code>`+testBuild+`</code></p>`) {
		t.Error("the footer does not name the build in a paragraph of its own")
	}
}

// TestAge checks how an age is worded at each scale, and that an instant
// in the future, which a skewed clock produces, reads as just now.
func TestAge(t *testing.T) {
	cases := map[time.Duration]string{
		-time.Minute:     "just now",
		20 * time.Second: "just now",
		time.Minute:      "1 minute ago",
		59 * time.Minute: "59 minutes ago",
		90 * time.Minute: "1 hour ago",
		47 * time.Hour:   "47 hours ago",
		72 * time.Hour:   "3 days ago",
	}
	for elapsed, want := range cases {
		if got := age(elapsed); got != want {
			t.Errorf("age(%s) = %q, want %q", elapsed, got, want)
		}
	}
}

// TestSearchSubscribe checks that a page of search results offers the
// search as a feed, which is how a reader follows it.
func TestSearchSubscribe(t *testing.T) {
	handler, _ := newSite(t, inboxImported)
	_, _, body := get(t, handler, "/nixpkgs/?q=dfn%3Apkgs%2Fhello")
	mustContain(t, body, `href="/nixpkgs/?q=dfn%3Apkgs%2Fhello&amp;x=A"`, "lei q")
}

// TestNumberQuery checks that typing a thread number into the search box
// goes to the thread.
func TestNumberQuery(t *testing.T) {
	handler, _ := newSite(t, inboxImported)
	for _, query := range []string{"4242", "%234242", "+4242+"} {
		status, location, _ := get(t, handler, "/nixpkgs/?q="+query)
		if status != http.StatusFound || location != "/nixpkgs/4242" {
			t.Errorf("q=%s: status %d, location %q", query, status, location)
		}
	}
}

// TestListingAtTime checks the address public-inbox links every message
// to: the list with a time, which is public-inbox's listing of the
// threads up to that time. The site's own front page has no listing by
// time, so the request is sent to the same address under /lore/, where
// public-inbox answers.
func TestListingAtTime(t *testing.T) {
	handler, _ := newSite(t, inboxImported)
	status, location, _ := get(t, handler, "/nixpkgs/?t=20260724015832")
	if status != http.StatusFound || location != "/lore/nixpkgs/?t=20260724015832" {
		t.Errorf("status %d, location %q", status, location)
	}
}

// TestRobots checks what the site tells crawlers to stay away from: it
// asks for /robots.txt and expects a rule for every client that forbids
// public-inbox's interface under /lore/ and the filtered listings of an
// account, and expects that public-inbox was not asked.
func TestRobots(t *testing.T) {
	handler, fake := newSite(t, inboxImported)
	status, _, body := get(t, handler, "/robots.txt")
	if status != http.StatusOK {
		t.Fatalf("status = %d: %s", status, body)
	}
	mustContain(t, body,
		"User-agent: *\n",
		"Disallow: /lore/\n",
		"Disallow: /u/*?\n",
	)
	if fake.saw("/robots.txt") {
		t.Error("/robots.txt was forwarded to public-inbox")
	}
}

// TestPassThrough checks what the site leaves to public-inbox: a search
// in a machine-readable format, the feeds and git repositories under the
// list, and everything under /lore/, which is public-inbox's own
// interface with the prefix taken off.
func TestPassThrough(t *testing.T) {
	handler, fake := newSite(t, inboxImported)
	cases := map[string]string{
		"/nixpkgs/?q=hello&x=m":   "/nixpkgs/?q=hello&x=m",
		"/nixpkgs/new.atom":       "/nixpkgs/new.atom",
		"/nixpkgs/git/0.git/HEAD": "/nixpkgs/git/0.git/HEAD",
		"/lore/nixpkgs/":          "/nixpkgs/",
		"/lore/nixpkgs/?q=hello":  "/nixpkgs/?q=hello",
		"/manifest.js.gz":         "/manifest.js.gz",
	}
	for asked, forwarded := range cases {
		status, _, body := get(t, handler, asked)
		if status != http.StatusOK || !strings.Contains(body, "upstream answered") {
			t.Errorf("%s: status %d, body %q", asked, status, body)
		}
		if !fake.saw(forwarded) {
			t.Errorf("%s was not forwarded as %s", asked, forwarded)
		}
	}
}

// TestHome checks the front page: both threads with their number and
// state, the newest first, and the filters by kind and state.
func TestHome(t *testing.T) {
	handler, _ := newSite(t, inboxImported)
	status, _, body := get(t, handler, "/")
	if status != http.StatusOK {
		t.Fatalf("status = %d: %s", status, body)
	}
	mustContain(t, body,
		`href="/nixpkgs/4242"`,
		`class="state merged"`,
		`href="/nixpkgs/17"`,
		`class="state open"`,
		"hello: segfault on aarch64",
	)
	if strings.Index(body, `href="/nixpkgs/4242"`) > strings.Index(body, `href="/nixpkgs/17"`) {
		t.Error("the thread updated last is not listed first")
	}

	// Only issues, then only what is merged.
	_, _, issues := get(t, handler, "/?kind=issues")
	if strings.Contains(issues, `href="/nixpkgs/4242"`) || !strings.Contains(issues, `href="/nixpkgs/17"`) {
		t.Error("the filter by kind does not keep exactly the issue")
	}
	_, _, merged := get(t, handler, "/?state=merged")
	if !strings.Contains(merged, `href="/nixpkgs/4242"`) || strings.Contains(merged, `href="/nixpkgs/17"`) {
		t.Error("the filter by state does not keep exactly the merged pull request")
	}
}

// TestThreadMoreCommits checks that the page of a pull request with more
// commits than the archive holds says so where the patches are: in the
// heading over them and in a note that links to GitHub. GitHub's answer in
// the fixture is edited to say that the commits go on past the first page.
func TestThreadMoreCommits(t *testing.T) {
	const onePage, cut = `"commits":{"pageInfo":{"hasNextPage":false}`, `"commits":{"pageInfo":{"hasNextPage":true}`
	handler, _ := newSiteFrom(t, inboxImported, func(raw []byte) []byte {
		var compact bytes.Buffer
		if err := json.Compact(&compact, raw); err != nil {
			t.Fatal(err)
		}
		return bytes.Replace(compact.Bytes(), []byte(onePage), []byte(cut), 1)
	})
	_, _, body := get(t, handler, "/nixpkgs/4242")
	mustContain(t, body,
		"<h2>The first 2 patches</h2>",
		"This pull request has more commits than the archive holds.",
		`<a href="https://github.com/NixOS/nixpkgs/pull/4242/commits">`,
	)

	// A pull request the archive holds whole says neither.
	whole, _ := newSite(t, inboxImported)
	_, _, body = get(t, whole, "/nixpkgs/4242")
	if strings.Contains(body, "more commits than") || strings.Contains(body, "The first 2 patches") {
		t.Error("a whole pull request is said to be cut short")
	}
}
