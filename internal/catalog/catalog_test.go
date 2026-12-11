package catalog

import (
	"errors"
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

// numbers lists the thread numbers of entries, in order.
func numbers(entries []Entry) []int {
	listed := make([]int, 0, len(entries))
	for _, held := range entries {
		listed = append(listed, held.Number)
	}
	return listed
}

// load appends entries to a new catalog file and loads the file.
func load(t *testing.T, entries ...Entry) *Catalog {
	t.Helper()
	path := filepath.Join(t.TempDir(), "catalog.jsonl")
	for _, appended := range entries {
		if err := Append(path, appended); err != nil {
			t.Fatal(err)
		}
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return loaded
}

// TestFromThreadClosedAt checks that an entry records when a thread was
// last merged or closed, and records nothing for a thread that is open
// again. Each thread here carries the events of a close and a reopen.
func TestFromThreadClosedAt(t *testing.T) {
	closed := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	events := []thread.Event{
		{Kind: thread.EventClosed, At: closed.AddDate(0, 0, -2)},
		{Kind: thread.EventReopened, At: closed.AddDate(0, 0, -1)},
		{Kind: thread.EventMerged, At: closed},
	}
	merged := FromThread(&thread.Thread{Number: 7, State: thread.StateMerged, Events: events})
	if !merged.ClosedAt.Equal(closed) {
		t.Errorf("a merged thread closed at %v, want %v", merged.ClosedAt, closed)
	}
	open := FromThread(&thread.Thread{Number: 8, State: thread.StateOpen, Events: events[:2]})
	if !open.ClosedAt.IsZero() {
		t.Errorf("an open thread closed at %v", open.ClosedAt)
	}
}

// TestLoadKeepsNewest checks that the line with the later update wins
// when a thread has several lines, whichever order the lines are in. A
// refresh of old entries runs beside the fetcher, and a refreshed line may
// land after the line of a newer fetch. Between two lines of the same
// update the later line wins, which is how a refresh replaces an entry.
func TestLoadKeepsNewest(t *testing.T) {
	newer := entry(1, thread.KindIssue, 9)
	newer.Title = "newer"
	stale := entry(1, thread.KindIssue, 4)
	stale.Title = "stale"
	refreshed := newer
	refreshed.Title = "refreshed"

	if got, _ := load(t, newer, stale).Get(1); got.Title != "newer" {
		t.Errorf("a stale line replaced a newer one: %q", got.Title)
	}
	if got, _ := load(t, newer, refreshed).Get(1); got.Title != "refreshed" {
		t.Errorf("a later line of the same update did not win: %q", got.Title)
	}
}

// TestListFilters checks the filters of a listing one at a time: the
// author without regard to case, a label, and the month a thread was
// opened in. The catalog holds three threads that differ in each.
func TestListFilters(t *testing.T) {
	december := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	first := entry(1, thread.KindIssue, 1)
	first.Author, first.CreatedAt = "Alice", december.AddDate(0, -1, 3)
	second := entry(2, thread.KindPullRequest, 2)
	second.Author, second.CreatedAt, second.Labels = "bob", december.AddDate(0, 0, 4), []string{"6.topic: python"}
	third := entry(3, thread.KindPullRequest, 3)
	third.Author, third.CreatedAt = "alice", december.AddDate(0, 0, 9)
	loaded := load(t, first, second, third)

	cases := map[string]struct {
		filter Filter
		want   []int
	}{
		"author": {Filter{Author: "alice"}, []int{3, 1}},
		"label":  {Filter{Label: "6.topic: python"}, []int{2}},
		"month":  {Filter{CreatedFrom: december, CreatedBefore: december.AddDate(0, 1, 0)}, []int{3, 2}},
	}
	for name, test := range cases {
		got := numbers(loaded.List(test.filter, OrderUpdated, 0, 10))
		if len(got) != len(test.want) || loaded.Count(test.filter) != len(test.want) {
			t.Errorf("%s: got %v, want %v", name, got, test.want)
			continue
		}
		for index := range got {
			if got[index] != test.want[index] {
				t.Errorf("%s: got %v, want %v", name, got, test.want)
			}
		}
	}
}

// TestListOrders checks the orders of a listing: by update, by number
// both ways, which is the order threads were opened in, and by replies.
// The three threads here have a different order under each.
func TestListOrders(t *testing.T) {
	first := entry(1, thread.KindIssue, 9)
	first.Replies = 5
	second := entry(2, thread.KindIssue, 1)
	second.Replies = 50
	third := entry(3, thread.KindIssue, 5)
	loaded := load(t, first, second, third)

	cases := map[Order][]int{
		OrderUpdated: {1, 3, 2},
		OrderNewest:  {3, 2, 1},
		OrderOldest:  {1, 2, 3},
		OrderReplies: {2, 1, 3},
	}
	for order, want := range cases {
		got := numbers(loaded.List(Filter{}, order, 0, 10))
		for index := range want {
			if len(got) != len(want) || got[index] != want[index] {
				t.Errorf("order %d: got %v, want %v", order, got, want)
				break
			}
		}
	}

	// A page of a listing starts after the offset.
	if got := numbers(loaded.List(Filter{}, OrderOldest, 1, 1)); len(got) != 1 || got[0] != 2 {
		t.Errorf("the second page of one = %v", got)
	}
}

// TestRefresh checks that a refresh fills in what an older catalog did not
// record: a closed thread without the instant of its close gets a new
// line that has the instant, an open thread and a thread that cannot be
// read are left alone, and a second refresh finds nothing to do. The
// reader here stands in for the spool.
func TestRefresh(t *testing.T) {
	path := filepath.Join(t.TempDir(), "catalog.jsonl")
	closed := entry(1, thread.KindIssue, 5)
	closed.State = thread.StateClosed
	unreadable := entry(3, thread.KindIssue, 5)
	unreadable.State = thread.StateClosed
	for _, appended := range []Entry{closed, entry(2, thread.KindIssue, 6), unreadable} {
		if err := Append(path, appended); err != nil {
			t.Fatal(err)
		}
	}
	closedAt := closed.UpdatedAt.Add(-time.Hour)
	read := func(number int) (*thread.Thread, error) {
		if number != closed.Number {
			return nil, errors.New("not in the spool")
		}
		return &thread.Thread{
			Number:    number,
			Kind:      thread.KindIssue,
			State:     thread.StateClosed,
			UpdatedAt: closed.UpdatedAt,
			Events:    []thread.Event{{Kind: thread.EventClosed, At: closedAt}},
		}, nil
	}

	refreshed, err := Refresh(path, read)
	if err != nil || refreshed != 1 {
		t.Fatalf("refreshed %d entries, %v; want 1", refreshed, err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := loaded.Get(closed.Number); !got.ClosedAt.Equal(closedAt) {
		t.Errorf("closed at %v, want %v", got.ClosedAt, closedAt)
	}
	if again, err := Refresh(path, read); err != nil || again != 0 {
		t.Errorf("a second refresh wrote %d entries, %v", again, err)
	}
}

// TestFromThreadReplies checks what counts as a reply: a comment, a
// comment on the diff, and a review that says something itself, with
// words or with a verdict. GitHub wraps every answer in a diff's
// conversation in a review of its own, without words and with the state
// "commented", and such a wrapper is not a reply. The thread has one
// comment and four reviews, of which two are wrappers.
func TestFromThreadReplies(t *testing.T) {
	inline := []thread.ReviewComment{{ID: 1}}
	summed := FromThread(&thread.Thread{
		Number:   7,
		Kind:     thread.KindPullRequest,
		Comments: []thread.Comment{{ID: 1}},
		Reviews: []thread.Review{
			{State: thread.ReviewCommented, Comments: inline},
			{State: thread.ReviewCommented, Body: " \n", Comments: inline},
			{State: thread.ReviewCommented, Body: "Two things below.", Comments: inline},
			{State: thread.ReviewApproved},
		},
	})

	// One comment, three comments on the diff, and the two reviews that
	// say something.
	const want = 6
	if summed.Replies != want {
		t.Errorf("replies = %d, want %d", summed.Replies, want)
	}
}

// TestRefreshRecounts checks that a refresh rewrites an entry that no
// longer says what its thread sums up to, whatever the difference, and
// leaves an entry that does. The catalog holds an open thread with a
// reply count from an older way of counting, and one that is current.
func TestRefreshRecounts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "catalog.jsonl")
	stored := map[int]*thread.Thread{
		1: {Number: 1, Kind: thread.KindIssue, State: thread.StateOpen, Comments: []thread.Comment{{ID: 1}}},
		2: {Number: 2, Kind: thread.KindIssue, State: thread.StateOpen},
	}
	stale := FromThread(stored[1])
	stale.Replies = 9
	for _, appended := range []Entry{stale, FromThread(stored[2])} {
		if err := Append(path, appended); err != nil {
			t.Fatal(err)
		}
	}
	read := func(number int) (*thread.Thread, error) { return stored[number], nil }

	refreshed, err := Refresh(path, read)
	if err != nil || refreshed != 1 {
		t.Fatalf("refreshed %d entries, %v; want 1", refreshed, err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := loaded.Get(1); got.Replies != 1 {
		t.Errorf("replies = %d after the refresh, want 1", got.Replies)
	}
}
