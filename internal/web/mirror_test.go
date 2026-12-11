package web

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	// testMirrorPrefix is where the site of the tests mirrors its parts.
	testMirrorPrefix = "https://git.example/owner/nixlore-nixpkgs-"

	// uploadPackQuery is what git asks the refs of a repository with
	// when git clones or fetches.
	uploadPackQuery = "?service=git-upload-pack"
)

// newMirroredSite builds a site that mirrors its parts, and marks each of
// the given parts as pushed at the instant the part is given with.
func newMirroredSite(t *testing.T, pushed map[int]time.Time) (http.Handler, *upstream) {
	t.Helper()
	marks := t.TempDir()
	for part, at := range pushed {
		mark := filepath.Join(marks, partName(part))
		if err := os.WriteFile(mark, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(mark, at, at); err != nil {
			t.Fatal(err)
		}
	}
	return newSiteWith(t, inboxImported, func(raw []byte) []byte { return raw }, func(config *Config) {
		config.Mirror = Mirror{Prefix: testMirrorPrefix, Marks: marks}
	})
}

// TestCloneRedirect checks that git is sent to the mirror for the refs of
// a part that was pushed a minute ago, under each of the three addresses
// a part has. The Location keeps the path and the query git asked with,
// which git needs to learn the repository's new address.
func TestCloneRedirect(t *testing.T) {
	handler, fake := newMirroredSite(t, map[int]time.Time{0: testNow().Add(-time.Minute)})
	wanted := testMirrorPrefix + "0/info/refs" + uploadPackQuery
	for _, path := range []string{
		"/nixpkgs/0/info/refs",
		"/nixpkgs/git/0.git/info/refs",
		"/lore/nixpkgs/0/info/refs",
		"/lore/nixpkgs/git/0.git/info/refs",
	} {
		status, location, _ := get(t, handler, path+uploadPackQuery)
		if status != http.StatusFound || location != wanted {
			t.Errorf("%s: status %d, Location %q, want a redirect to %s", path, status, location, wanted)
		}
	}
	if len(fake.requests) != 0 {
		t.Errorf("public-inbox was asked: %v", fake.requests)
	}
}

// TestCloneStaysWithoutMirror checks every request for refs that
// public-inbox must answer itself: for a part that was never pushed, for
// a part whose last push is older than mirrorFreshness, for a fetch over
// the dumb protocol, which asks without a service, for a push, and for an
// address that names no part. Each is asked of a site whose part 0 is
// mirrored, and must reach the stand-in for public-inbox.
func TestCloneStaysWithoutMirror(t *testing.T) {
	handler, fake := newMirroredSite(t, map[int]time.Time{
		0: testNow().Add(-time.Minute),
		2: testNow().Add(-mirrorFreshness - time.Minute),
	})
	cases := map[string]string{
		"/nixpkgs/1/info/refs" + uploadPackQuery:                        "/nixpkgs/1/info/refs" + uploadPackQuery,
		"/nixpkgs/2/info/refs" + uploadPackQuery:                        "/nixpkgs/2/info/refs" + uploadPackQuery,
		"/nixpkgs/0/info/refs":                                          "/nixpkgs/0/info/refs",
		"/nixpkgs/0/info/refs?service=git-receive-pack":                 "/nixpkgs/0/info/refs?service=git-receive-pack",
		"/nixpkgs/4242@nixpkgs.nixlore.dev/info/refs" + uploadPackQuery: "/nixpkgs/4242@nixpkgs.nixlore.dev/info/refs" + uploadPackQuery,
		"/lore/nixpkgs/git/1.git/info/refs" + uploadPackQuery:           "/nixpkgs/git/1.git/info/refs" + uploadPackQuery,
		"/nixpkgs/git/-0.git/info/refs" + uploadPackQuery:               "/nixpkgs/git/-0.git/info/refs" + uploadPackQuery,
		"/nixpkgs/git/00.git/info/refs" + uploadPackQuery:               "/nixpkgs/git/00.git/info/refs" + uploadPackQuery,
	}
	for asked, forwarded := range cases {
		status, location, body := get(t, handler, asked)
		if status != http.StatusOK || !strings.Contains(body, "upstream answered") {
			t.Errorf("%s: status %d, Location %q, body %q", asked, status, location, body)
		}
		if !fake.saw(forwarded) {
			t.Errorf("%s was not forwarded as %s", asked, forwarded)
		}
	}
}

// TestCloneWithoutMirrorConfigured checks that a site that was told of no
// mirror leaves the refs of a part to public-inbox.
func TestCloneWithoutMirrorConfigured(t *testing.T) {
	handler, fake := newSite(t, inboxImported)
	asked := "/nixpkgs/0/info/refs" + uploadPackQuery
	status, _, body := get(t, handler, asked)
	if status != http.StatusOK || !strings.Contains(body, "upstream answered") {
		t.Errorf("status %d, body %q", status, body)
	}
	if !fake.saw(asked) {
		t.Errorf("%s was not forwarded", asked)
	}
}

// TestClonePageNamesMirror checks that the clone page says where the
// clones come from once the first part is mirrored, with a link to that
// part's repository, and says nothing of a mirror before.
func TestClonePageNamesMirror(t *testing.T) {
	mirrored, _ := newMirroredSite(t, map[int]time.Time{0: testNow().Add(-time.Minute)})
	_, _, body := get(t, mirrored, "/clone")
	mustContain(t, body, `<a href="`+testMirrorPrefix+`0">`)

	waiting, _ := newMirroredSite(t, nil)
	_, _, body = get(t, waiting, "/clone")
	if strings.Contains(body, testMirrorPrefix) {
		t.Errorf("the page names a mirror that holds nothing")
	}
}
