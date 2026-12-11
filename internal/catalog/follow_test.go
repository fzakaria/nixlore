package catalog

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/fzakaria/nixlore/internal/thread"
)

// appendAll appends entries to a catalog file, and fails the test when
// one cannot be written.
func appendAll(t *testing.T, path string, entries ...Entry) {
	t.Helper()
	for _, appended := range entries {
		if err := Append(path, appended); err != nil {
			t.Fatal(err)
		}
	}
}

// sameListings fails the test unless two catalogs list the same threads
// in every order.
func sameListings(t *testing.T, got, want *Catalog) {
	t.Helper()
	if got.Len() != want.Len() {
		t.Errorf("holds %d threads, want %d", got.Len(), want.Len())
	}
	for _, order := range []Order{OrderUpdated, OrderNewest, OrderOldest, OrderReplies} {
		listed, expected := got.List(Filter{}, order, 0, want.Len()), want.List(Filter{}, order, 0, want.Len())
		if !reflect.DeepEqual(listed, expected) {
			t.Errorf("order %d lists %v, want %v", order, listed, expected)
		}
	}
}

// TestFollower checks that a follower keeps a catalog up to date with its
// file by reading only what was appended. After every change to the file
// the follower's catalog is compared, in every order, with one loaded
// from scratch. The changes are: a first load, no change, appended lines
// that add a thread and update another, a line that is only half written,
// a compaction that replaces the file, and the file's removal.
func TestFollower(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	follower := NewFollower(path)
	check := func(step string) *Catalog {
		t.Helper()
		followed, err := follower.Catalog()
		if err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		loaded, err := Load(path)
		if err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		sameListings(t, followed, loaded)
		return followed
	}

	// A file that does not exist yet is an empty catalog.
	if empty := check("no file"); empty.Len() != 0 {
		t.Errorf("a missing file holds %d threads", empty.Len())
	}

	// The first load.
	appendAll(t, path, entry(1, thread.KindIssue, 1), entry(2, thread.KindPullRequest, 2), entry(3, thread.KindIssue, 3))
	first := check("first load")

	// A file that did not change gives the same catalog, not a copy.
	if again := check("no change"); again != first {
		t.Error("an unchanged file was loaded again")
	}

	// Appended lines: a new thread, and an update that moves the oldest
	// thread to the top and gives it the most replies.
	updated := entry(1, thread.KindIssue, 9)
	updated.Replies = 40
	appendAll(t, path, entry(4, thread.KindIssue, 4), updated)
	second := check("appended lines")
	if second == first {
		t.Error("appended lines did not give a new catalog")
	}
	if got, _ := second.Get(1); got.Replies != updated.Replies {
		t.Errorf("thread 1 has %d replies after its update", got.Replies)
	}
	if got, _ := first.Get(1); got.Replies != 0 {
		t.Error("the catalog handed out earlier changed under its reader")
	}
	if first.Len() != 3 {
		t.Errorf("the catalog handed out earlier now holds %d threads", first.Len())
	}

	// A line without its end is not read until the end arrives.
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, fileMode)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	const half, rest = `{"number":5,"kind":"issue","title":"late",`, `"state":"OPEN","createdAt":"2026-12-05T00:00:00Z","updatedAt":"2026-12-05T00:00:00Z","replies":0}` + "\n"
	if _, err := file.WriteString(half); err != nil {
		t.Fatal(err)
	}
	partial, err := follower.Catalog()
	if err != nil {
		t.Fatalf("half a line: %v", err)
	}
	if partial.Len() != 4 {
		t.Errorf("half a line gave %d threads, want 4", partial.Len())
	}
	if _, err := file.WriteString(rest); err != nil {
		t.Fatal(err)
	}
	if whole := check("the rest of the line"); whole.Len() != 5 {
		t.Errorf("the whole line gave %d threads, want 5", whole.Len())
	}

	// A compaction puts a new file in place, which is read whole.
	if _, _, err := Compact(path); err != nil {
		t.Fatal(err)
	}
	appendAll(t, path, entry(6, thread.KindIssue, 6))
	if compacted := check("after a compaction"); compacted.Len() != 6 {
		t.Errorf("after a compaction the catalog holds %d threads, want 6", compacted.Len())
	}

	// A file that is gone is an empty catalog again.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if gone := check("removed"); gone.Len() != 0 {
		t.Errorf("a removed file holds %d threads", gone.Len())
	}
}

// TestCompact checks that a compaction leaves one line for every thread,
// the line a load would have kept: the one of the latest update, wherever
// in the file the line was. The file holds five lines about two threads,
// with the line that counts for the first thread in the middle.
func TestCompact(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	appendAll(t, path,
		entry(1, thread.KindIssue, 1),
		entry(2, thread.KindIssue, 2),
		entry(1, thread.KindIssue, 8),
		entry(1, thread.KindIssue, 5),
		entry(2, thread.KindIssue, 3),
	)
	before, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if before.Stale() != 3 {
		t.Errorf("the catalog counts %d stale lines, want 3", before.Stale())
	}

	kept, dropped, err := Compact(path)
	if err != nil || kept != 2 || dropped != 3 {
		t.Fatalf("kept %d lines and dropped %d, %v; want 2 and 3", kept, dropped, err)
	}
	after, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	sameListings(t, after, before)
	if after.Stale() != 0 {
		t.Errorf("a compacted catalog counts %d stale lines", after.Stale())
	}
	if got, _ := after.Get(1); got.UpdatedAt.Day() != 8 {
		t.Errorf("thread 1 was kept as of day %d, want 8", got.UpdatedAt.Day())
	}

	// The file still takes lines.
	appendAll(t, path, entry(3, thread.KindIssue, 4))
	if grown, _ := Load(path); grown.Len() != 3 {
		t.Errorf("the compacted file holds %d threads after an append, want 3", grown.Len())
	}
}

// TestBloated checks when a catalog asks for a compaction: once its stale
// lines are more than a set share of its threads, and not for the few
// stale lines an hour of syncing leaves. The first file has one stale
// line for eight threads and the second has four.
func TestBloated(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	for number := 1; number <= 8; number++ {
		appendAll(t, path, entry(number, thread.KindIssue, 1))
	}
	appendAll(t, path, entry(1, thread.KindIssue, 2))
	few, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if few.Bloated() {
		t.Error("one stale line in eight threads asks for a compaction")
	}

	appendAll(t, path, entry(2, thread.KindIssue, 2), entry(3, thread.KindIssue, 2), entry(4, thread.KindIssue, 2))
	many, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !many.Bloated() {
		t.Error("four stale lines in eight threads ask for no compaction")
	}
}

// TestAppendWaitsForCompaction checks that an append and a compaction
// never run at once, since a line appended while the file is rewritten
// would be lost. The test holds the lock a compaction holds, starts an
// append, and sees the append finish only after the lock is released.
func TestAppendWaitsForCompaction(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	unlock, err := lock(path)
	if err != nil {
		t.Fatal(err)
	}
	finished := make(chan error, 1)
	go func() { finished <- Append(path, entry(1, thread.KindIssue, 1)) }()

	// The append is still waiting a moment later.
	const moment = 100 * time.Millisecond
	select {
	case <-finished:
		t.Fatal("an append went ahead while the lock was held")
	case <-time.After(moment):
	}

	unlock()
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	if loaded, _ := Load(path); loaded.Len() != 1 {
		t.Error("the append that waited wrote nothing")
	}
}
