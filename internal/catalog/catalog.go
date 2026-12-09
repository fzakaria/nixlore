// Package catalog keeps one line about every thread of a spool: enough to
// list threads and show their state without opening half a million files.
//
// The catalog is a log. The fetcher appends a line whenever it stores a
// thread, and the last line for a number is the one that counts. A reader
// loads the whole file, which is about a hundred bytes a thread.
package catalog

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"time"

	"github.com/fzakaria/nixlore/internal/thread"
)

const (
	// FileName is the name of the catalog inside a spool.
	FileName = "catalog.jsonl"

	// fileMode is the permission of a new catalog file.
	fileMode = 0o644

	// maxLineBytes bounds one line of the file. A title is at most 256
	// characters and a thread has at most a few dozen labels.
	maxLineBytes = 1024 * 1024
)

// Entry is what the catalog knows about one thread.
type Entry struct {
	Number    int          `json:"number"`
	Kind      thread.Kind  `json:"kind"`
	Title     string       `json:"title"`
	Author    string       `json:"author"`
	State     thread.State `json:"state"`
	Draft     bool         `json:"draft,omitempty"`
	CreatedAt time.Time    `json:"createdAt"`
	UpdatedAt time.Time    `json:"updatedAt"`
	Labels    []string     `json:"labels,omitempty"`

	// Replies counts the comments, the reviews and the comments on the
	// diff.
	Replies int `json:"replies"`
}

// FromThread sums a thread up as a catalog entry.
func FromThread(t *thread.Thread) Entry {
	summed := Entry{
		Number:    t.Number,
		Kind:      t.Kind,
		Title:     t.Title,
		Author:    t.Author,
		State:     t.State,
		Draft:     t.Draft,
		CreatedAt: t.CreatedAt,
		UpdatedAt: t.UpdatedAt,
		Replies:   len(t.Comments) + len(t.Reviews),
	}
	for _, label := range t.Labels {
		summed.Labels = append(summed.Labels, label.Name)
	}
	for _, review := range t.Reviews {
		summed.Replies += len(review.Comments)
	}
	return summed
}

// Append adds an entry to the catalog file, creating the file when it is
// missing.
func Append(path string, entry Entry) error {
	line, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, fileMode)
	if err != nil {
		return err
	}
	if _, err := file.Write(append(line, '\n')); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}

// Filter narrows a listing. The zero Filter matches every thread.
type Filter struct {
	// Kind keeps only issues or only pull requests.
	Kind thread.Kind

	// State keeps only threads in one state.
	State thread.State
}

// matches says whether an entry passes the filter.
func (f Filter) matches(entry Entry) bool {
	if f.Kind != "" && entry.Kind != f.Kind {
		return false
	}
	if f.State != "" && entry.State != f.State {
		return false
	}
	return true
}

// Catalog is a loaded catalog file.
type Catalog struct {
	byNumber map[int]Entry

	// recent holds every entry, the most recently updated first.
	recent []Entry
}

// Load reads a catalog file. A file that does not exist is an empty
// catalog.
func Load(path string) (*Catalog, error) {
	loaded := &Catalog{byNumber: map[int]Entry{}}
	file, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return loaded, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()

	// A later line for a number replaces an earlier one.
	scanner := bufio.NewScanner(file)
	scanner.Buffer(nil, maxLineBytes)
	for scanner.Scan() {
		var entry Entry
		if err := json.Unmarshal(scanner.Bytes(), &entry); err != nil {
			return nil, fmt.Errorf("read %s: %w", path, err)
		}
		loaded.byNumber[entry.Number] = entry
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}

	// Threads updated at the same instant are ordered by number, so the
	// listing is the same on every load.
	loaded.recent = make([]Entry, 0, len(loaded.byNumber))
	for _, entry := range loaded.byNumber {
		loaded.recent = append(loaded.recent, entry)
	}
	sort.Slice(loaded.recent, func(i, j int) bool {
		left, right := loaded.recent[i], loaded.recent[j]
		if !left.UpdatedAt.Equal(right.UpdatedAt) {
			return left.UpdatedAt.After(right.UpdatedAt)
		}
		return left.Number > right.Number
	})
	return loaded, nil
}

// Len is the number of threads in the catalog.
func (c *Catalog) Len() int {
	return len(c.byNumber)
}

// Get returns the entry of a thread.
func (c *Catalog) Get(number int) (Entry, bool) {
	entry, ok := c.byNumber[number]
	return entry, ok
}

// Current says whether the catalog holds a thread as GitHub last saw it
// change: at the given instant, or later. A sync skips such a thread.
func (c *Catalog) Current(number int, updatedAt time.Time) bool {
	held, ok := c.Get(number)
	if !ok {
		return false
	}
	return !held.UpdatedAt.Before(updatedAt)
}

// Count is the number of threads that pass the filter.
func (c *Catalog) Count(filter Filter) int {
	count := 0
	for _, entry := range c.recent {
		if filter.matches(entry) {
			count++
		}
	}
	return count
}

// Recent returns up to limit threads that pass the filter, the most
// recently updated first, after skipping offset of them.
func (c *Catalog) Recent(filter Filter, offset, limit int) []Entry {
	var page []Entry
	skipped := 0
	for _, entry := range c.recent {
		if !filter.matches(entry) {
			continue
		}
		if skipped < offset {
			skipped++
			continue
		}
		if len(page) == limit {
			break
		}
		page = append(page, entry)
	}
	return page
}
