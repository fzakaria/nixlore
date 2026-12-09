package mail

import (
	"strings"
	"testing"
	"time"

	"github.com/fzakaria/nixlore/internal/patch"
	"github.com/fzakaria/nixlore/internal/thread"
)

// testList is the list every test converts for.
var testList = List{Name: "nixpkgs", Domain: "nixlore.dev"}

// fakePatches is a PatchSource that serves patches from a map and reports
// every other commit as missing.
type fakePatches map[string]*patch.Patch

func (f fakePatches) Patch(oid string) (*patch.Patch, error) {
	found, ok := f[oid]
	if !ok {
		return nil, patch.ErrMissing
	}
	return found, nil
}

// at returns the instant the given number of minutes after a fixed start,
// so a test can order the parts of a thread.
func at(minutes int) time.Time {
	start := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	return start.Add(time.Duration(minutes) * time.Minute)
}

// pullRequest is a two-commit pull request with a comment, an approving
// review that has one comment on the diff and a reply to it, and a merge.
func pullRequest() (*thread.Thread, fakePatches) {
	const first, second = "1111111111111111111111111111111111111111", "2222222222222222222222222222222222222222"
	pull := &thread.Thread{
		Owner:     "NixOS",
		Repo:      "nixpkgs",
		Number:    4242,
		Kind:      thread.KindPullRequest,
		Title:     "hello: 2.12 -> 2.13",
		Body:      "Bumps hello.\r\n\r\nTested on x86_64-linux.",
		Author:    "alice",
		CreatedAt: at(0),
		BaseRef:   "master",
		BaseOID:   "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		Commits: []thread.Commit{
			{OID: first, Headline: "hello: 2.12 -> 2.13"},
			{OID: second, Headline: "hello: add versionCheckHook"},
		},
		Comments: []thread.Comment{
			{ID: 900, Author: "bob", Body: "Builds for me.", CreatedAt: at(5)},
		},
		Reviews: []thread.Review{
			{
				ID:          700,
				Author:      "carol",
				State:       thread.ReviewApproved,
				Body:        "Looks good.",
				SubmittedAt: at(10),
				Comments: []thread.ReviewComment{
					{
						ID:        800,
						Author:    "carol",
						Body:      "Why not finalAttrs?",
						CreatedAt: at(10),
						Path:      "pkgs/by-name/he/hello/package.nix",
						DiffHunk:  "@@ -1,2 +1,2 @@\n-old\n+new",
					},
				},
			},
			{
				ID:          701,
				Author:      "alice",
				State:       thread.ReviewCommented,
				SubmittedAt: at(12),
				Comments: []thread.ReviewComment{
					{
						ID:        801,
						Author:    "alice",
						Body:      "Fixed.",
						CreatedAt: at(12),
						Path:      "pkgs/by-name/he/hello/package.nix",
						DiffHunk:  "@@ -1,2 +1,2 @@\n-old\n+new",
						ReplyTo:   800,
					},
				},
			},
		},
		Events: []thread.Event{
			{Kind: thread.EventMerged, Actor: "dave", At: at(20), CommitOID: "cccccccccccccccccccccccccccccccccccccccc", Ref: "master"},
			{Kind: thread.EventClosed, Actor: "dave", At: at(20)},
		},
	}
	patches := fakePatches{
		first: {
			OID:     first,
			Author:  patch.Author{Name: "Alice Example", Email: "alice@example.org"},
			Subject: "hello: 2.12 -> 2.13",
			Body:    "---\n package.nix | 2 +-\n\ndiff --git a/pkgs/by-name/he/hello/package.nix b/pkgs/by-name/he/hello/package.nix\n",
			Paths:   []string{"pkgs/by-name/he/hello/package.nix"},
		},
		second: {
			OID:     second,
			Author:  patch.Author{Name: "Alice Example", Email: "alice@example.org"},
			Subject: "hello: add versionCheckHook",
			Body:    "---\n other.nix | 1 +\n\ndiff --git a/other.nix b/other.nix\n",
			Paths:   []string{"other.nix"},
		},
	}
	return pull, patches
}

// byID indexes messages by Message-ID and fails the test on a duplicate.
func byID(t *testing.T, messages []Message) map[string]Message {
	t.Helper()
	index := make(map[string]Message, len(messages))
	for _, message := range messages {
		if _, seen := index[message.ID]; seen {
			t.Fatalf("duplicate Message-ID %s", message.ID)
		}
		index[message.ID] = message
	}
	return index
}

// TestConvertPullRequest checks the shape of a converted pull request: one
// cover letter, one message per commit, and one reply per comment, review,
// review comment and merge, each threaded under the right parent. It
// converts the fixture of pullRequest and looks messages up by Message-ID.
func TestConvertPullRequest(t *testing.T) {
	pull, patches := pullRequest()
	messages, err := Converter{List: testList, Patches: patches}.Convert(pull)
	if err != nil {
		t.Fatal(err)
	}
	index := byID(t, messages)

	// The cover letter carries the pull request's body and the series count.
	const root = "<4242@nixpkgs.nixlore.dev>"
	cover, ok := index[root]
	if !ok {
		t.Fatalf("no cover letter %s in %d messages", root, len(messages))
	}
	if cover.Subject != "[PATCH 0/2] hello: 2.12 -> 2.13" {
		t.Errorf("cover subject = %q", cover.Subject)
	}
	if cover.From.Addr != "alice@users.noreply.github.com" || cover.Login != "alice" {
		t.Errorf("cover from = %q, login = %q", cover.From.Addr, cover.Login)
	}
	if !strings.Contains(cover.Body, "Bumps hello.\n\nTested on x86_64-linux.") {
		t.Errorf("cover body lost the pull request body or kept CRLF: %q", cover.Body)
	}
	if !strings.Contains(cover.Body, "base-commit: bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb") {
		t.Errorf("cover body has no base-commit: %q", cover.Body)
	}
	if !strings.Contains(cover.Body, "https://github.com/NixOS/nixpkgs/pull/4242") {
		t.Errorf("cover body has no link: %q", cover.Body)
	}

	// Each commit is a numbered patch that replies to the cover letter and
	// keeps the commit's author.
	second, ok := index["<4242.patch.222222222222@nixpkgs.nixlore.dev>"]
	if !ok {
		t.Fatal("no message for the second commit")
	}
	if second.Subject != "[PATCH 2/2] hello: add versionCheckHook" {
		t.Errorf("patch subject = %q", second.Subject)
	}
	if second.InReplyTo != root {
		t.Errorf("patch replies to %q", second.InReplyTo)
	}
	if second.From.Addr != "alice@example.org" {
		t.Errorf("patch from = %q", second.From.Addr)
	}

	// A comment on the thread replies to the cover letter.
	comment, ok := index["<4242.c900@nixpkgs.nixlore.dev>"]
	if !ok {
		t.Fatal("no message for the comment")
	}
	if comment.Subject != "Re: [PATCH 0/2] hello: 2.12 -> 2.13" || comment.InReplyTo != root {
		t.Errorf("comment subject %q replies to %q", comment.Subject, comment.InReplyTo)
	}

	// An approval says so and ends in the trailer that b4 collects.
	review, ok := index["<4242.r700@nixpkgs.nixlore.dev>"]
	if !ok {
		t.Fatal("no message for the approving review")
	}
	if !strings.HasPrefix(review.Body, "Approved.\n\nLooks good.") {
		t.Errorf("review body = %q", review.Body)
	}
	if !strings.HasSuffix(review.Body, "Reviewed-by: carol <carol@users.noreply.github.com>\n") {
		t.Errorf("review body has no trailer: %q", review.Body)
	}

	// A comment on the diff replies to the patch that touches the file and
	// quotes the hunk it is about.
	inline, ok := index["<4242.rc800@nixpkgs.nixlore.dev>"]
	if !ok {
		t.Fatal("no message for the review comment")
	}
	if inline.InReplyTo != "<4242.patch.111111111111@nixpkgs.nixlore.dev>" {
		t.Errorf("review comment replies to %q", inline.InReplyTo)
	}
	wantQuote := "> diff --git a/pkgs/by-name/he/hello/package.nix b/pkgs/by-name/he/hello/package.nix\n> @@ -1,2 +1,2 @@\n> -old\n> +new\n\nWhy not finalAttrs?\n"
	if inline.Body != wantQuote {
		t.Errorf("review comment body = %q", inline.Body)
	}

	// A reply to a review comment replies to that comment's message.
	reply, ok := index["<4242.rc801@nixpkgs.nixlore.dev>"]
	if !ok {
		t.Fatal("no message for the reply to the review comment")
	}
	if reply.InReplyTo != inline.ID {
		t.Errorf("reply replies to %q", reply.InReplyTo)
	}

	// A review with no summary and no verdict makes no message of its own.
	if _, ok := index["<4242.r701@nixpkgs.nixlore.dev>"]; ok {
		t.Error("an empty review became a message")
	}

	// The merge is one message, and the close GitHub records with every
	// merge is not another.
	merged, ok := index["<4242.merged."+unix(at(20))+"@nixpkgs.nixlore.dev>"]
	if !ok {
		t.Fatal("no message for the merge")
	}
	if !strings.Contains(merged.Body, "Merged into master as cccccccccccccccccccccccccccccccccccccccc.") {
		t.Errorf("merge body = %q", merged.Body)
	}
	const wantCount = 8
	if len(messages) != wantCount {
		t.Errorf("got %d messages, want %d", len(messages), wantCount)
	}

	// Every reply names the cover letter first in References.
	for _, message := range messages {
		if message.ID == root {
			continue
		}
		if len(message.References) == 0 || message.References[0] != root {
			t.Errorf("%s has References %v", message.ID, message.References)
		}
	}
}

// TestConvertMissingCommit checks that a commit git does not have still
// gets its place in the series, with a body that says the patch is
// missing. It converts the fixture with an empty patch source.
func TestConvertMissingCommit(t *testing.T) {
	pull, _ := pullRequest()
	messages, err := Converter{List: testList, Patches: fakePatches{}}.Convert(pull)
	if err != nil {
		t.Fatal(err)
	}
	index := byID(t, messages)

	first, ok := index["<4242.patch.111111111111@nixpkgs.nixlore.dev>"]
	if !ok {
		t.Fatal("no message for the missing commit")
	}
	if first.Subject != "[PATCH 1/2] hello: 2.12 -> 2.13" {
		t.Errorf("subject = %q", first.Subject)
	}
	if !strings.Contains(first.Body, "1111111111111111111111111111111111111111") {
		t.Errorf("body does not name the commit: %q", first.Body)
	}

	// With no patch to say which files it touches, a comment on the diff
	// falls back to the message of the review it belongs to.
	inline := index["<4242.rc800@nixpkgs.nixlore.dev>"]
	if inline.InReplyTo != "<4242.r700@nixpkgs.nixlore.dev>" {
		t.Errorf("review comment replies to %q", inline.InReplyTo)
	}
}

// TestConvertIssue checks that an issue has no patch prefix, that its
// comments reply to it, and that a close carries its reason. It converts
// a small issue built in the test.
func TestConvertIssue(t *testing.T) {
	issue := &thread.Thread{
		Owner:     "NixOS",
		Repo:      "nixpkgs",
		Number:    17,
		Kind:      thread.KindIssue,
		Title:     "hello: segfault on aarch64",
		Body:      "It crashes.",
		CreatedAt: at(0),
		Comments: []thread.Comment{
			{ID: 1, Author: "bob", Body: "Same here.", CreatedAt: at(1)},
		},
		Events: []thread.Event{
			{Kind: thread.EventClosed, Actor: "dave", At: at(2), Reason: thread.CloseNotPlanned},
		},
	}
	messages, err := Converter{List: testList, Patches: fakePatches{}}.Convert(issue)
	if err != nil {
		t.Fatal(err)
	}
	index := byID(t, messages)

	// An issue whose author's account is gone is from GitHub's ghost.
	root := index["<17@nixpkgs.nixlore.dev>"]
	if root.Subject != "hello: segfault on aarch64" {
		t.Errorf("issue subject = %q", root.Subject)
	}
	if root.From.Addr != "ghost@users.noreply.github.com" || root.Login != "ghost" {
		t.Errorf("issue from = %q, login = %q", root.From.Addr, root.Login)
	}

	closed, ok := index["<17.closed."+unix(at(2))+"@nixpkgs.nixlore.dev>"]
	if !ok {
		t.Fatal("no message for the close")
	}
	if closed.Body != "Closed as not planned.\n" {
		t.Errorf("close body = %q", closed.Body)
	}
	const wantCount = 3
	if len(messages) != wantCount {
		t.Errorf("got %d messages, want %d", len(messages), wantCount)
	}
}

// TestConvertOrder checks that the cover letter comes first, the patches
// next in series order, and the replies after them by date. It reads the
// Message-IDs of the converted fixture in order.
func TestConvertOrder(t *testing.T) {
	pull, patches := pullRequest()
	messages, err := Converter{List: testList, Patches: patches}.Convert(pull)
	if err != nil {
		t.Fatal(err)
	}

	var got []string
	for _, message := range messages {
		local := strings.TrimPrefix(message.ID, "<4242")
		got = append(got, strings.TrimSuffix(local, "@nixpkgs.nixlore.dev>"))
	}
	want := []string{"", ".patch.111111111111", ".patch.222222222222", ".c900", ".r700", ".rc800", ".rc801", ".merged." + unix(at(20))}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("order = %v, want %v", got, want)
	}
}

// fakeIdentities is an Identities that knows the addresses in a map.
type fakeIdentities map[string]Address

func (f fakeIdentities) Lookup(login string) (Address, bool) {
	found, ok := f[login]
	return found, ok
}

// TestConvertIdentities checks that a login with a known address writes
// from that address, in the From header and in the review trailer, and
// that every other login keeps GitHub's noreply address. It converts the
// fixture with an address for one of its three commenters.
func TestConvertIdentities(t *testing.T) {
	pull, patches := pullRequest()
	identities := fakeIdentities{"carol": {Name: "Carol Example", Addr: "carol@example.org"}}
	messages, err := Converter{List: testList, Patches: patches, Identities: identities}.Convert(pull)
	if err != nil {
		t.Fatal(err)
	}
	index := byID(t, messages)

	review := index["<4242.r700@nixpkgs.nixlore.dev>"]
	if review.From.Addr != "carol@example.org" || review.From.Name != "Carol Example" {
		t.Errorf("review from = %+v", review.From)
	}
	if review.Login != "carol" {
		t.Errorf("a real address lost the login: %q", review.Login)
	}
	if !strings.HasSuffix(review.Body, "Reviewed-by: Carol Example <carol@example.org>\n") {
		t.Errorf("review trailer: %q", review.Body)
	}
	comment := index["<4242.c900@nixpkgs.nixlore.dev>"]
	if comment.From.Addr != "bob@users.noreply.github.com" {
		t.Errorf("comment from = %+v", comment.From)
	}
}

// TestConvertLongHunk checks that a comment on the diff quotes only the
// end of a long hunk, which is where the commented line is. It converts a
// review comment whose hunk has more lines than the quote keeps.
func TestConvertLongHunk(t *testing.T) {
	pull, patches := pullRequest()
	var hunk strings.Builder
	hunk.WriteString("@@ -1,40 +1,40 @@")
	const hunkLines = 40
	for line := 1; line <= hunkLines; line++ {
		hunk.WriteString("\n line " + unix(at(line)))
	}
	pull.Reviews[0].Comments[0].DiffHunk = hunk.String()

	messages, err := Converter{List: testList, Patches: patches}.Convert(pull)
	if err != nil {
		t.Fatal(err)
	}
	body := byID(t, messages)["<4242.rc800@nixpkgs.nixlore.dev>"].Body

	// The hunk header, a mark for what was cut, and the last lines remain.
	if !strings.Contains(body, "> @@ -1,40 +1,40 @@\n> [...]\n") {
		t.Errorf("quote has no header or no cut mark: %q", body)
	}
	if strings.Contains(body, ">  line "+unix(at(1))+"\n") {
		t.Error("quote kept the first line of the hunk")
	}
	if !strings.Contains(body, ">  line "+unix(at(hunkLines))+"\n\nWhy not finalAttrs?") {
		t.Errorf("quote lost the commented line: %q", body)
	}
}

// TestConvertTruncatedPatch checks that a patch too large to carry whole
// says where the whole patch is. It converts the fixture with its first
// patch marked as truncated.
func TestConvertTruncatedPatch(t *testing.T) {
	pull, patches := pullRequest()
	patches[pull.Commits[0].OID].Truncated = true
	messages, err := Converter{List: testList, Patches: patches}.Convert(pull)
	if err != nil {
		t.Fatal(err)
	}

	first := byID(t, messages)["<4242.patch.111111111111@nixpkgs.nixlore.dev>"]
	want := "The whole patch: https://github.com/NixOS/nixpkgs/commit/1111111111111111111111111111111111111111.patch\n"
	if !strings.HasSuffix(first.Body, want) {
		t.Errorf("body does not link the whole patch: %q", first.Body)
	}
}
