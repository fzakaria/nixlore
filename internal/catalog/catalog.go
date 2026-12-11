// Package catalog keeps one line about every thread of a spool: enough to
// list threads and show their state without opening half a million files.
//
// The catalog is a log. The fetcher appends a line whenever it stores a
// thread, and the last line for a number is the one that counts. A reader
// loads the whole file, which is about a hundred bytes a thread.
package catalog

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"iter"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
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

	// ClosedAt is when a thread that is not open was last merged or
	// closed. The instant is zero for an open thread, and for an entry
	// written before the catalog recorded it.
	ClosedAt time.Time `json:"closedAt,omitzero"`

	// Replies counts what somebody wrote in answer: the comments, the
	// comments on the diff, and the reviews that say something
	// themselves. See spoken.
	Replies int `json:"replies"`
}

// spoken reports whether a review says something itself, with words or
// with a verdict. GitHub wraps every answer in a diff's conversation in a
// review of its own, without words and in the state "commented". Such a
// wrapper is not a reply: the comment inside the wrapper is.
func spoken(review thread.Review) bool {
	return strings.TrimSpace(review.Body) != "" || review.State != thread.ReviewCommented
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
		Replies:   len(t.Comments),
	}
	for _, label := range t.Labels {
		summed.Labels = append(summed.Labels, label.Name)
	}
	for _, review := range t.Reviews {
		summed.Replies += len(review.Comments)
		if spoken(review) {
			summed.Replies++
		}
	}

	// A thread that is open again was not closed for good, so only a
	// thread that is closed now has an instant, the one of its last
	// merge or close.
	if t.State == thread.StateOpen {
		return summed
	}
	for _, event := range t.Events {
		ended := event.Kind == thread.EventMerged || event.Kind == thread.EventClosed
		if ended && event.At.After(summed.ClosedAt) {
			summed.ClosedAt = event.At
		}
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

// Refresh brings the entries of a catalog file up to what the catalog
// records today, and returns how many entries it wrote. An entry goes
// stale when the catalog learns to record something new, as it did with
// ClosedAt, or to count differently, as it did with Replies.
//
// Refresh reads every thread again, with the function given, and appends
// a new line when the thread no longer sums up to its entry. The fetcher
// may append to the file meanwhile: Load keeps the line of the later
// update. A thread that cannot be read is left as it is.
func Refresh(path string, read func(number int) (*thread.Thread, error)) (int, error) {
	held, err := Load(path)
	if err != nil {
		return 0, err
	}
	refreshed := 0
	for entry := range held.All() {
		stored, err := read(entry.Number)
		if err != nil {
			continue
		}

		// Two entries are the same when they are written the same.
		fresh := FromThread(stored)
		before, err := json.Marshal(entry)
		if err != nil {
			return refreshed, err
		}
		after, err := json.Marshal(fresh)
		if err != nil {
			return refreshed, err
		}
		if bytes.Equal(before, after) {
			continue
		}
		if err := Append(path, fresh); err != nil {
			return refreshed, err
		}
		refreshed++
	}
	return refreshed, nil
}

// Filter narrows a listing. The zero Filter matches every thread.
type Filter struct {
	// Kind keeps only issues or only pull requests.
	Kind thread.Kind

	// State keeps only threads in one state.
	State thread.State

	// Author keeps only threads one account opened. GitHub does not
	// tell the cases of a login apart, and neither does the filter.
	Author string

	// Label keeps only threads that carry a label.
	Label string

	// CreatedFrom and CreatedBefore keep only threads opened at or after
	// the first instant and before the second. A zero instant leaves
	// that side open.
	CreatedFrom   time.Time
	CreatedBefore time.Time
}

// matches says whether an entry passes the filter.
func (f Filter) matches(entry Entry) bool {
	if f.Kind != "" && entry.Kind != f.Kind {
		return false
	}
	if f.State != "" && entry.State != f.State {
		return false
	}
	if f.Author != "" && !strings.EqualFold(entry.Author, f.Author) {
		return false
	}
	if f.Label != "" && !slices.Contains(entry.Labels, f.Label) {
		return false
	}
	if !f.CreatedFrom.IsZero() && entry.CreatedAt.Before(f.CreatedFrom) {
		return false
	}
	if !f.CreatedBefore.IsZero() && !entry.CreatedAt.Before(f.CreatedBefore) {
		return false
	}
	return true
}

// Order is the order of a listing.
type Order int

const (
	// OrderUpdated lists the most recently updated thread first.
	OrderUpdated Order = iota

	// OrderNewest lists the most recently opened thread first. GitHub
	// numbers threads as they are opened, so this is the order of the
	// numbers, the highest first.
	OrderNewest

	// OrderOldest lists the thread opened first, first.
	OrderOldest

	// OrderReplies lists the thread with the most replies first.
	OrderReplies
)

// Catalog is a loaded catalog file.
type Catalog struct {
	byNumber map[int]Entry

	// recent holds every entry, the most recently updated first.
	recent []Entry

	// newest holds every entry by number, the highest first, and
	// discussed holds every entry by replies, the most first. Each is
	// sorted the first time a listing asks for the order.
	newest        []Entry
	newestOnce    sync.Once
	discussed     []Entry
	discussedOnce sync.Once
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

	// A later line for a number replaces an earlier one, unless the
	// earlier line is of a later update: a refresh of old entries runs
	// beside the fetcher, and may write its line after the fetcher's.
	scanner := bufio.NewScanner(file)
	scanner.Buffer(nil, maxLineBytes)
	for scanner.Scan() {
		var entry Entry
		if err := json.Unmarshal(scanner.Bytes(), &entry); err != nil {
			return nil, fmt.Errorf("read %s: %w", path, err)
		}
		if held, ok := loaded.byNumber[entry.Number]; ok && held.UpdatedAt.After(entry.UpdatedAt) {
			continue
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

// All returns every entry of the catalog, in no particular order.
func (c *Catalog) All() iter.Seq[Entry] {
	return func(yield func(Entry) bool) {
		for _, entry := range c.recent {
			if !yield(entry) {
				return
			}
		}
	}
}

// Recent returns up to limit threads that pass the filter, the most
// recently updated first, after skipping offset of them.
func (c *Catalog) Recent(filter Filter, offset, limit int) []Entry {
	return c.List(filter, OrderUpdated, offset, limit)
}

// ordered returns every entry in an order.
func (c *Catalog) ordered(order Order) iter.Seq[Entry] {
	switch order {
	case OrderNewest, OrderOldest:
		c.newestOnce.Do(func() {
			c.newest = slices.Clone(c.recent)
			sort.Slice(c.newest, func(i, j int) bool {
				return c.newest[i].Number > c.newest[j].Number
			})
		})
		if order == OrderOldest {
			return func(yield func(Entry) bool) {
				for _, entry := range slices.Backward(c.newest) {
					if !yield(entry) {
						return
					}
				}
			}
		}
		return slices.Values(c.newest)

	case OrderReplies:
		// The stable sort keeps threads with as many replies in the
		// order of their updates.
		c.discussedOnce.Do(func() {
			c.discussed = slices.Clone(c.recent)
			sort.SliceStable(c.discussed, func(i, j int) bool {
				return c.discussed[i].Replies > c.discussed[j].Replies
			})
		})
		return slices.Values(c.discussed)
	}
	return slices.Values(c.recent)
}

// List returns up to limit threads that pass the filter, in an order,
// after skipping offset of them.
func (c *Catalog) List(filter Filter, order Order, offset, limit int) []Entry {
	var page []Entry
	skipped := 0
	for entry := range c.ordered(order) {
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
