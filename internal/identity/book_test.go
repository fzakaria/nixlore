package identity

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/fzakaria/nixlore/internal/thread"
)

// commitBy is a commit GitHub ties to a login, authored on a day of
// December 2026.
func commitBy(login, name, email string, day int) thread.Commit {
	return thread.Commit{
		AuthorLogin: login,
		AuthorName:  name,
		AuthorEmail: email,
		AuthoredAt:  time.Date(2026, 12, day, 0, 0, 0, 0, time.UTC),
	}
}

// TestObserve checks which commits teach the book an address: one GitHub
// ties to a login does, and the newest such commit wins. A commit with no
// login, with a noreply address or with no address teaches nothing. It
// feeds the book one thread and looks the logins up.
func TestObserve(t *testing.T) {
	book := New()
	book.Observe(&thread.Thread{Commits: []thread.Commit{
		commitBy("alice", "Alice Old", "old@example.org", 1),
		commitBy("alice", "Alice Example", "alice@example.org", 5),
		commitBy("alice", "Alice Older", "older@example.org", 3),
		commitBy("", "Nobody", "nobody@example.org", 5),
		commitBy("bob", "Bob", "1234+bob@users.noreply.github.com", 5),
		commitBy("carol", "Carol", "", 5),
		commitBy("dave", "", "dave@example.org", 5),
	}})

	// The newest commit of alice decides her name and address.
	alice, ok := book.Lookup("alice")
	if !ok || alice.Addr != "alice@example.org" || alice.Name != "Alice Example" {
		t.Errorf("alice = %+v, known = %v", alice, ok)
	}

	// A commit without a name falls back to the login.
	dave, ok := book.Lookup("dave")
	if !ok || dave.Name != "dave" {
		t.Errorf("dave = %+v, known = %v", dave, ok)
	}

	for _, login := range []string{"bob", "carol", "", "nobody"} {
		if found, ok := book.Lookup(login); ok {
			t.Errorf("%q is known as %+v", login, found)
		}
	}
}

// TestOptOut checks that a login that opted out is never looked up, even
// though the book has seen its address. It opts one of two logins out.
func TestOptOut(t *testing.T) {
	book := New()
	book.Observe(&thread.Thread{Commits: []thread.Commit{
		commitBy("alice", "Alice", "alice@example.org", 1),
		commitBy("erin", "Erin", "erin@example.org", 1),
	}})
	book.OptOut([]string{"Alice"})

	if _, ok := book.Lookup("alice"); ok {
		t.Error("a login that opted out is still looked up")
	}
	if _, ok := book.Lookup("erin"); !ok {
		t.Error("opting one login out removed another")
	}
}

// TestSaveLoad checks that a saved book loads with the same entries, and
// that loading a file that does not exist gives an empty book. It saves
// to a temporary directory.
func TestSaveLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "identities.json")
	empty, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := empty.Lookup("alice"); ok {
		t.Error("an empty book knows alice")
	}

	empty.Observe(&thread.Thread{Commits: []thread.Commit{commitBy("alice", "Alice", "alice@example.org", 1)}})
	if err := empty.Save(path); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	alice, ok := loaded.Lookup("alice")
	if !ok || alice.Addr != "alice@example.org" {
		t.Errorf("alice = %+v, known = %v", alice, ok)
	}
}
