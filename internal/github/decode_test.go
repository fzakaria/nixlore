package github

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fzakaria/nixlore/internal/thread"
)

// readFixture returns a file of testdata. The fixtures have the shape of
// GitHub's GraphQL answer for one issue or pull request, with made-up
// content.
func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return content
}

// TestDecodePullRequest checks that every part of a pull request GitHub
// returns lands in the model: the commits with their authors, the
// comments, the reviews with their comments on the diff, and the merge.
// It decodes testdata/pull.json and compares fields.
func TestDecodePullRequest(t *testing.T) {
	got, err := Decode("NixOS", "nixpkgs", readFixture(t, "pull.json"))
	if err != nil {
		t.Fatal(err)
	}

	// The thread itself.
	if got.Kind != thread.KindPullRequest || got.Number != 4242 || got.Author != "alice" {
		t.Errorf("thread = %s #%d by %q", got.Kind, got.Number, got.Author)
	}
	if got.URL() != "https://github.com/NixOS/nixpkgs/pull/4242" {
		t.Errorf("url = %q", got.URL())
	}
	if !got.CreatedAt.Equal(time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("created at %v", got.CreatedAt)
	}
	if got.BaseRef != "master" || !strings.HasPrefix(got.BaseOID, "bbbb") {
		t.Errorf("base = %q at %q", got.BaseRef, got.BaseOID)
	}

	// What the web pages show next to the title.
	if got.State != thread.StateMerged || got.Draft {
		t.Errorf("state = %q, draft = %v", got.State, got.Draft)
	}
	if !got.UpdatedAt.Equal(time.Date(2026, 12, 9, 10, 20, 0, 0, time.UTC)) {
		t.Errorf("updated at %v", got.UpdatedAt)
	}
	if len(got.Labels) != 2 || got.Labels[1].Name != "6.topic: python" || got.Labels[1].Color != "fef2c0" {
		t.Errorf("labels = %+v", got.Labels)
	}
	if got.Additions != 3 || got.Deletions != 2 || got.ChangedFiles != 2 {
		t.Errorf("size = +%d -%d in %d files", got.Additions, got.Deletions, got.ChangedFiles)
	}

	// GitHub's own rendering of each body comes along.
	if got.BodyHTML != "<p>Bumps hello.</p>" || got.Comments[0].BodyHTML != "<p>Builds for me.</p>" {
		t.Errorf("rendered bodies = %q, %q", got.BodyHTML, got.Comments[0].BodyHTML)
	}
	if got.Reviews[0].BodyHTML != "<p>Looks good.</p>" || got.Reviews[0].Comments[0].BodyHTML != "<p>Why not finalAttrs?</p>" {
		t.Errorf("rendered review = %q, %q", got.Reviews[0].BodyHTML, got.Reviews[0].Comments[0].BodyHTML)
	}

	// The commits. Only the first has an author GitHub ties to a login.
	if len(got.Commits) != 2 {
		t.Fatalf("got %d commits", len(got.Commits))
	}
	first := got.Commits[0]
	if first.Headline != "hello: 2.12 -> 2.13" || first.AuthorLogin != "alice" || first.AuthorEmail != "alice@example.org" {
		t.Errorf("first commit = %+v", first)
	}
	if got.Commits[1].AuthorLogin != "" {
		t.Errorf("second commit has login %q", got.Commits[1].AuthorLogin)
	}

	// The comments. An ID past 32 bits survives, and a deleted account
	// leaves the author empty.
	if len(got.Comments) != 2 {
		t.Fatalf("got %d comments", len(got.Comments))
	}
	if got.Comments[0].ID != 4900000001 || got.Comments[0].Author != "bob" {
		t.Errorf("first comment = %+v", got.Comments[0])
	}
	if got.Comments[1].Author != "" {
		t.Errorf("comment of a deleted account has author %q", got.Comments[1].Author)
	}

	// The review and its comments on the diff.
	if len(got.Reviews) != 1 || len(got.Reviews[0].Comments) != 2 {
		t.Fatalf("reviews = %+v", got.Reviews)
	}
	review := got.Reviews[0]
	if review.State != thread.ReviewApproved || review.Author != "carol" || review.Body != "Looks good." {
		t.Errorf("review = %+v", review)
	}
	reply := review.Comments[1]
	if reply.ReplyTo != 800 || reply.Path != "pkgs/by-name/he/hello/package.nix" || !strings.Contains(reply.DiffHunk, "+new") {
		t.Errorf("reply = %+v", reply)
	}

	// The merge and the close that comes with it.
	if len(got.Events) != 2 {
		t.Fatalf("got %d events", len(got.Events))
	}
	merge := got.Events[0]
	if merge.Kind != thread.EventMerged || merge.Actor != "dave" || merge.Ref != "master" || !strings.HasPrefix(merge.CommitOID, "cccc") {
		t.Errorf("merge = %+v", merge)
	}

	// The fixture says there are more reviews than the page holds.
	if strings.Join(got.Truncated, " ") != "reviews" {
		t.Errorf("truncated = %v", got.Truncated)
	}
}

// TestDecodeIssue checks an issue: no commits or reviews, and a close
// with its reason. It decodes testdata/issue.json.
func TestDecodeIssue(t *testing.T) {
	got, err := Decode("NixOS", "nixpkgs", readFixture(t, "issue.json"))
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != thread.KindIssue || got.Author != "erin" || got.State != thread.StateOpen {
		t.Errorf("thread = %s by %q, %s", got.Kind, got.Author, got.State)
	}
	if got.URL() != "https://github.com/NixOS/nixpkgs/issues/17" {
		t.Errorf("url = %q", got.URL())
	}
	if len(got.Commits) != 0 || len(got.Reviews) != 0 {
		t.Errorf("an issue has %d commits and %d reviews", len(got.Commits), len(got.Reviews))
	}
	if len(got.Events) != 2 {
		t.Fatalf("got %d events", len(got.Events))
	}
	if got.Events[0].Kind != thread.EventClosed || got.Events[0].Reason != thread.CloseNotPlanned {
		t.Errorf("close = %+v", got.Events[0])
	}
	if got.Events[1].Kind != thread.EventReopened || got.Events[1].Actor != "" {
		t.Errorf("reopen = %+v", got.Events[1])
	}
	if len(got.Truncated) != 0 {
		t.Errorf("truncated = %v", got.Truncated)
	}
}

// TestDecodeUnknown checks that an answer that is neither an issue nor a
// pull request is an error and not an empty thread. It decodes a node of
// another type.
func TestDecodeUnknown(t *testing.T) {
	if _, err := Decode("NixOS", "nixpkgs", []byte(`{"__typename":"Discussion","number":1}`)); err == nil {
		t.Error("a discussion decoded without an error")
	}
}
