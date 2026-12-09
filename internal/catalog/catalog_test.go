package catalog

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/fzakaria/nixlore/internal/thread"
)

// entry is a catalog entry updated on a day of December 2026.
func entry(number int, kind thread.Kind, day int) Entry {
	return Entry{
		Number:    number,
		Kind:      kind,
		Title:     "thread",
		State:     thread.StateOpen,
		UpdatedAt: time.Date(2026, 12, day, 0, 0, 0, 0, time.UTC),
	}
}

// TestFromThread checks that an entry sums a thread up: who, what state,
// which labels, and how many replies of every kind. It sums up a pull
// request with one comment and one review that has two comments.
func TestFromThread(t *testing.T) {
	got := FromThread(&thread.Thread{
		Number:   7,
		Kind:     thread.KindPullRequest,
		Title:    "hello: 2.12 -> 2.13",
		Author:   "alice",
		State:    thread.StateMerged,
		Labels:   []thread.Label{{Name: "6.topic: python"}},
		Comments: []thread.Comment{{ID: 1}},
		Reviews:  []thread.Review{{ID: 2, Comments: []thread.ReviewComment{{ID: 3}, {ID: 4}}}},
	})
	if got.Number != 7 || got.Author != "alice" || got.State != thread.StateMerged {
		t.Errorf("entry = %+v", got)
	}
	if len(got.Labels) != 1 || got.Labels[0] != "6.topic: python" {
		t.Errorf("labels = %v", got.Labels)
	}
	const wantReplies = 4
	if got.Replies != wantReplies {
		t.Errorf("replies = %d, want %d", got.Replies, wantReplies)
	}
}

// TestAppendLoad checks that the catalog file is a log: the last entry
// appended for a number is the one that counts, and the threads come back
// with the most recently updated first. It appends four entries, two of
// them for the same thread, and loads the file.
func TestAppendLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "catalog.jsonl")
	for _, appended := range []Entry{
		entry(1, thread.KindIssue, 1),
		entry(2, thread.KindPullRequest, 5),
		entry(3, thread.KindPullRequest, 3),
		entry(1, thread.KindIssue, 9),
	} {
		if err := Append(path, appended); err != nil {
			t.Fatal(err)
		}
	}

	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	const wantThreads = 3
	if loaded.Len() != wantThreads {
		t.Fatalf("catalog holds %d threads, want %d", loaded.Len(), wantThreads)
	}

	// Thread 1 was appended twice, and its later entry moved it to the top.
	recent := loaded.Recent(Filter{}, 0, wantThreads)
	if len(recent) != wantThreads || recent[0].Number != 1 || recent[1].Number != 2 || recent[2].Number != 3 {
		t.Errorf("recent = %+v", recent)
	}
	first, ok := loaded.Get(1)
	if !ok || first.UpdatedAt.Day() != 9 {
		t.Errorf("thread 1 = %+v, known = %v", first, ok)
	}

	// A filter by kind and a page past the first entry.
	pulls := loaded.Recent(Filter{Kind: thread.KindPullRequest}, 1, wantThreads)
	if len(pulls) != 1 || pulls[0].Number != 3 {
		t.Errorf("second pull request = %+v", pulls)
	}
	if count := loaded.Count(Filter{Kind: thread.KindPullRequest}); count != 2 {
		t.Errorf("counted %d pull requests, want 2", count)
	}
}

// TestLoadMissing checks that a catalog file that does not exist is an
// empty catalog, which is what a fresh spool has.
func TestLoadMissing(t *testing.T) {
	loaded, err := Load(filepath.Join(t.TempDir(), "absent.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Len() != 0 {
		t.Errorf("an absent catalog holds %d threads", loaded.Len())
	}
}

// TestCurrent checks which threads a sync may skip: a thread the catalog
// holds at the listed instant or a later one. A thread the catalog lacks,
// or holds from before the listed instant, has to be fetched. It loads a
// catalog with one entry and asks about three instants.
func TestCurrent(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	if err := Append(path, entry(7, thread.KindIssue, 5)); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}

	day := func(day int) time.Time {
		return time.Date(2026, 12, day, 0, 0, 0, 0, time.UTC)
	}
	if !loaded.Current(7, day(5)) || !loaded.Current(7, day(4)) {
		t.Error("a thread held at the listed instant or later is not current")
	}
	if loaded.Current(7, day(6)) {
		t.Error("a thread that changed after the catalog saw it is current")
	}
	if loaded.Current(8, day(1)) {
		t.Error("a thread the catalog lacks is current")
	}
}
