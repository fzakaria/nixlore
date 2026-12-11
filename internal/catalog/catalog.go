// Package catalog keeps one line about every thread of a spool: enough to
// list threads and show their state without opening half a million files.
//
// The catalog is a log. The fetcher appends a line whenever it stores a
// thread, and the line of the latest update of a number is the one that
// counts. A line is a few hundred bytes.
//
// A program that runs once loads the whole file with Load. The site keeps
// a Follower, which reads only the lines appended since its last look. The
// lines that no longer count are dropped by Compact, which rewrites the
// file. Append and Compact share a lock, so no line is appended to a file
// that is being replaced.
package catalog

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"iter"
	"maps"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/fzakaria/nixlore/internal/thread"
)

const (
	// FileName is the name of the catalog inside a spool.
	FileName = "catalog.jsonl"

	// fileMode is the permission of a new catalog file.
	fileMode = 0o644

	// lockSuffix follows the name of a catalog file to name the file
	// whose lock an append and a compaction take. The lock is not on
	// the catalog file itself, because a compaction replaces that file.
	lockSuffix = ".lock"

	// compactSuffix follows the name of a catalog file to name the file
	// a compaction writes, before the file takes the catalog's place.
	compactSuffix = ".compact"

	// lineEnd ends every line of the file.
	lineEnd = '\n'

	// staleShare sets when a catalog asks for a compaction: once its
	// stale lines are more than one in staleShare of its threads.
	staleShare = 4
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

// lock takes the lock of a catalog file, waiting for whoever holds it, and
// returns the function that gives the lock back. Append and Compact both
// take the lock, in every process that writes the catalog.
func lock(path string) (func(), error) {
	file, err := os.OpenFile(path+lockSuffix, os.O_CREATE|os.O_RDWR, fileMode)
	if err != nil {
		return nil, err
	}

	// A signal may interrupt the wait, which is then taken up again.
	for {
		err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		file.Close()
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}

	// Closing the file gives the lock back.
	return func() { file.Close() }, nil
}

// Append adds an entry to the catalog file, creating the file when it is
// missing.
func Append(path string, entry Entry) error {
	line, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	unlock, err := lock(path)
	if err != nil {
		return err
	}
	defer unlock()
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, fileMode)
	if err != nil {
		return err
	}
	if _, err := file.Write(append(line, lineEnd)); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}

// Compact rewrites a catalog file with one line for every thread, the
// line that counts, and returns how many lines it kept and dropped. A
// file without a stale line is left alone.
//
// Compact holds the lock of the file while it works, so every Append
// waits and no line is lost. A reader that has the old file open keeps
// reading the old file, and a Follower notices the new one.
func Compact(path string) (kept, dropped int, err error) {
	unlock, err := lock(path)
	if err != nil {
		return 0, 0, err
	}
	defer unlock()

	loaded, err := Load(path)
	if err != nil {
		return 0, 0, err
	}
	if loaded.Stale() == 0 {
		return loaded.Len(), 0, nil
	}

	// The lines are written to a file beside the catalog, lowest number
	// first, and the file takes the catalog's place only when the file
	// is whole and on disk.
	temporary := path + compactSuffix
	file, err := os.OpenFile(temporary, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, fileMode)
	if err != nil {
		return 0, 0, err
	}
	written := bufio.NewWriter(file)
	encoder := json.NewEncoder(written)
	for entry := range loaded.ordered(OrderOldest) {
		if err = encoder.Encode(entry); err != nil {
			break
		}
	}
	if err == nil {
		err = written.Flush()
	}
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(temporary, path)
	}
	if err != nil {
		os.Remove(temporary)
		return 0, 0, fmt.Errorf("compact %s: %w", path, err)
	}
	return loaded.Len(), loaded.Stale(), nil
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

// Catalog is a catalog file as of one reading. A Catalog never changes
// once it is handed out, so a reader needs no lock.
type Catalog struct {
	byNumber map[int]*Entry

	// recent holds every entry, the most recently updated first.
	recent []*Entry

	// lines counts the lines of the file that the catalog was read
	// from, the stale ones included.
	lines int

	// newest holds every entry by number, the highest first, and
	// discussed holds every entry by replies, the most first. Each is
	// sorted the first time a listing asks for the order.
	newest        []*Entry
	newestOnce    sync.Once
	discussed     []*Entry
	discussedOnce sync.Once
}

// empty returns a catalog without a thread.
func empty() *Catalog {
	return &Catalog{byNumber: map[int]*Entry{}}
}

// moreRecent says whether the left entry comes before the right one in
// the order of updates. Threads updated at the same instant are ordered
// by number, so a listing is the same on every load.
func moreRecent(left, right *Entry) bool {
	if !left.UpdatedAt.Equal(right.UpdatedAt) {
		return left.UpdatedAt.After(right.UpdatedAt)
	}
	return left.Number > right.Number
}

// scan reads the whole lines of a catalog and puts the entry that counts
// for each number into found. scan returns how many lines it read and how
// many bytes they took. A last line without its end is still being
// written, and is left for the next reading.
//
// A later line for a number replaces an earlier one, unless the earlier
// line is of a later update: a refresh of old entries runs beside the
// fetcher, and may write its line after the fetcher's. base holds the
// entries of the lines read before these, and may be nil.
func scan(source io.Reader, base, found map[int]*Entry) (lines int, consumed int64, err error) {
	reader := bufio.NewReader(source)
	for {
		line, err := reader.ReadBytes(lineEnd)
		if errors.Is(err, io.EOF) {
			return lines, consumed, nil
		}
		if err != nil {
			return lines, consumed, err
		}
		lines++
		consumed += int64(len(line))

		entry := &Entry{}
		if err := json.Unmarshal(line, entry); err != nil {
			return lines, consumed, err
		}
		held, ok := found[entry.Number]
		if !ok {
			held, ok = base[entry.Number]
		}
		if ok && held.UpdatedAt.After(entry.UpdatedAt) {
			continue
		}
		found[entry.Number] = entry
	}
}

// with returns the catalog that follows this one once more lines were
// read: found holds the entry that counts for each number the lines are
// about, and lines is how many were read. The catalog itself is left as
// it is.
func (c *Catalog) with(found map[int]*Entry, lines int) *Catalog {
	next := &Catalog{byNumber: maps.Clone(c.byNumber), lines: c.lines + lines}
	fresh := make([]*Entry, 0, len(found))
	for number, entry := range found {
		next.byNumber[number] = entry
		fresh = append(fresh, entry)
	}
	sort.Slice(fresh, func(i, j int) bool { return moreRecent(fresh[i], fresh[j]) })

	// The order of updates is the old order without the entries that
	// were replaced, with the new entries merged in.
	next.recent = make([]*Entry, 0, len(next.byNumber))
	merged := 0
	for _, held := range c.recent {
		if _, replaced := found[held.Number]; replaced {
			continue
		}
		for merged < len(fresh) && moreRecent(fresh[merged], held) {
			next.recent = append(next.recent, fresh[merged])
			merged++
		}
		next.recent = append(next.recent, held)
	}
	next.recent = append(next.recent, fresh[merged:]...)
	return next
}

// Load reads a catalog file. A file that does not exist is an empty
// catalog.
func Load(path string) (*Catalog, error) {
	file, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return empty(), nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()

	found := map[int]*Entry{}
	lines, _, err := scan(file, nil, found)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return empty().with(found, lines), nil
}

// Follower keeps a catalog up to date with its file. Every call of
// Catalog reads the lines appended since the call before, which costs
// little however long the file is. A Follower is for one goroutine at a
// time.
type Follower struct {
	path string

	// source is the file as of the last reading, which tells a file
	// that was replaced, and offset is how far into the file that
	// reading went.
	source os.FileInfo
	offset int64

	current *Catalog
}

// NewFollower returns a follower of a catalog file. The file is first
// read when the catalog is asked for.
func NewFollower(path string) *Follower {
	return &Follower{path: path, current: empty()}
}

// Catalog returns the catalog as the file has it now. The catalog is the
// same one as last time when the file did not change. A file that does
// not exist is an empty catalog.
func (f *Follower) Catalog() (*Catalog, error) {
	file, err := os.Open(f.path)
	if errors.Is(err, fs.ErrNotExist) {
		if f.source != nil {
			f.source, f.offset, f.current = nil, 0, empty()
		}
		return f.current, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}

	// A compaction puts another file in place, and nothing else makes
	// the file shorter. Either way the file is read from its start.
	base, offset := f.current, f.offset
	if f.source == nil || !os.SameFile(f.source, info) || info.Size() < offset {
		base, offset = empty(), 0
	} else if info.Size() == offset {
		return f.current, nil
	}

	// Read what was appended.
	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		return nil, err
	}
	found := map[int]*Entry{}
	lines, consumed, err := scan(file, base.byNumber, found)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", f.path, err)
	}
	f.source, f.offset = info, offset+consumed
	if lines > 0 || base != f.current {
		f.current = base.with(found, lines)
	}
	return f.current, nil
}

// Stale is the number of lines of the file that no longer count, because
// a later line is about the same thread.
func (c *Catalog) Stale() int {
	return c.lines - len(c.byNumber)
}

// Bloated says whether the file is worth compacting: whether its stale
// lines are more than one in staleShare of its threads.
func (c *Catalog) Bloated() bool {
	return c.Stale()*staleShare > c.Len()
}

// Len is the number of threads in the catalog.
func (c *Catalog) Len() int {
	return len(c.byNumber)
}

// Get returns the entry of a thread.
func (c *Catalog) Get(number int) (Entry, bool) {
	entry, ok := c.byNumber[number]
	if !ok {
		return Entry{}, false
	}
	return *entry, true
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
		if filter.matches(*entry) {
			count++
		}
	}
	return count
}

// All returns every entry of the catalog, in no particular order.
func (c *Catalog) All() iter.Seq[Entry] {
	return func(yield func(Entry) bool) {
		for _, entry := range c.recent {
			if !yield(*entry) {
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
func (c *Catalog) ordered(order Order) iter.Seq[*Entry] {
	switch order {
	case OrderNewest, OrderOldest:
		c.newestOnce.Do(func() {
			c.newest = slices.Clone(c.recent)
			sort.Slice(c.newest, func(i, j int) bool {
				return c.newest[i].Number > c.newest[j].Number
			})
		})
		if order == OrderOldest {
			return func(yield func(*Entry) bool) {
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
		if !filter.matches(*entry) {
			continue
		}
		if skipped < offset {
			skipped++
			continue
		}
		if len(page) == limit {
			break
		}
		page = append(page, *entry)
	}
	return page
}
