// Package identity works out the mail address of a GitHub login from the
// commits of pull requests.
//
// GitHub's API names the account of a commit's author when the account has
// the commit's address on file. That pairing of a login with an address is
// GitHub's, made from an address the person put into a public commit. The
// book records nothing else: an address is never guessed from a name, and
// a noreply address is not an address.
package identity

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/fzakaria/nixlore/internal/mail"
	"github.com/fzakaria/nixlore/internal/thread"
)

const (
	// noreplySuffix ends the addresses GitHub gives an account that
	// hides its own. Mail sent to one goes nowhere.
	noreplySuffix = "noreply.github.com"

	// fileMode is the permission of a saved book.
	fileMode = 0o644
)

// Entry is what the book knows about one login.
type Entry struct {
	Name  string `json:"name"`
	Email string `json:"email"`

	// SeenAt is when the commit the entry comes from was authored. A
	// newer commit replaces the entry.
	SeenAt time.Time `json:"seenAt"`
}

// Book maps GitHub logins to addresses.
type Book struct {
	entries map[string]Entry

	// optedOut holds the logins, in lower case, that are never looked up.
	optedOut map[string]bool
}

// New returns an empty book.
func New() *Book {
	return &Book{entries: map[string]Entry{}, optedOut: map[string]bool{}}
}

// Load reads a book from a file. A file that does not exist is an empty
// book.
func Load(path string) (*Book, error) {
	book := New()
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return book, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &book.entries); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return book, nil
}

// Save writes the book to a file, with the logins in sorted order so the
// file changes only where the book did.
func (b *Book) Save(path string) error {
	raw, err := json.MarshalIndent(b.entries, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), fileMode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Observe learns from the commits of a thread.
func (b *Book) Observe(t *thread.Thread) {
	for _, commit := range t.Commits {
		// Only a commit GitHub ties to an account, with an address
		// that can receive mail, says anything.
		if commit.AuthorLogin == "" || commit.AuthorEmail == "" {
			continue
		}
		if strings.HasSuffix(strings.ToLower(commit.AuthorEmail), noreplySuffix) {
			continue
		}

		// The newest commit of a login wins.
		login := strings.ToLower(commit.AuthorLogin)
		known, seen := b.entries[login]
		if seen && !commit.AuthoredAt.After(known.SeenAt) {
			continue
		}
		name := commit.AuthorName
		if name == "" {
			name = commit.AuthorLogin
		}
		b.entries[login] = Entry{Name: name, Email: commit.AuthorEmail, SeenAt: commit.AuthoredAt}
	}
}

// OptOut makes the book forget how to look the logins up. The entries
// stay, so opting out is undone by not opting out.
func (b *Book) OptOut(logins []string) {
	for _, login := range logins {
		b.optedOut[strings.ToLower(strings.TrimSpace(login))] = true
	}
}

// Lookup returns the address of a login, and false for a login the book
// does not know or that opted out.
func (b *Book) Lookup(login string) (mail.Address, bool) {
	key := strings.ToLower(login)
	if b.optedOut[key] {
		return mail.Address{}, false
	}
	entry, ok := b.entries[key]
	if !ok {
		return mail.Address{}, false
	}
	return mail.Address{Name: entry.Name, Addr: entry.Email}, true
}
