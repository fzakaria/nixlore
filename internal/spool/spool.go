// Package spool keeps what was fetched from GitHub on disk: one JSON file
// per issue or pull request, exactly as GitHub answered.
//
// Keeping GitHub's answer, and not the messages made from it, means the
// whole archive can be converted again after the conversion changes,
// without asking GitHub half a million questions a second time.
package spool

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ErrAbsent says the spool holds no thread with the number.
var ErrAbsent = errors.New("thread is not in the spool")

const (
	// threadsDir holds the threads, in one directory per shard.
	threadsDir = "threads"

	// shardSize is how many thread numbers share one directory. A
	// repository with 600,000 threads makes 600 directories of at most
	// 1,000 files each.
	shardSize = 1000

	// threadExtension ends the name of every thread file.
	threadExtension = ".json"

	// stateFile holds what the spool remembers between runs.
	stateFile = "state.json"

	// IdentitiesFile is the name of the address book inside a spool.
	IdentitiesFile = "identities.json"

	// The permissions of what the spool creates.
	dirMode  = 0o755
	fileMode = 0o644
)

// Spool is a directory of fetched threads.
type Spool struct {
	dir string
}

// state is the content of stateFile.
type state struct {
	// Watermark is the instant up to which the spool has seen every
	// update of the repository.
	Watermark time.Time `json:"watermark"`
}

// Open returns the spool at dir, creating the directory when it is missing.
func Open(dir string) (*Spool, error) {
	if err := os.MkdirAll(filepath.Join(dir, threadsDir), dirMode); err != nil {
		return nil, fmt.Errorf("open spool: %w", err)
	}
	return &Spool{dir: dir}, nil
}

// Path returns the path of a file directly inside the spool.
func (s *Spool) Path(name string) string {
	return filepath.Join(s.dir, name)
}

// threadPath is where the thread with the number is stored.
func (s *Spool) threadPath(number int) string {
	shard := strconv.Itoa(number / shardSize)
	return filepath.Join(s.dir, threadsDir, shard, strconv.Itoa(number)+threadExtension)
}

// Put stores the JSON of a thread, replacing what was stored before.
func (s *Spool) Put(number int, raw []byte) error {
	path := s.threadPath(number)
	if err := os.MkdirAll(filepath.Dir(path), dirMode); err != nil {
		return fmt.Errorf("store #%d: %w", number, err)
	}
	return writeAtomically(path, raw)
}

// Has says whether the spool holds a thread.
func (s *Spool) Has(number int) bool {
	_, err := os.Stat(s.threadPath(number))
	return err == nil
}

// Get returns the JSON of a thread, or ErrAbsent.
func (s *Spool) Get(number int) ([]byte, error) {
	raw, err := os.ReadFile(s.threadPath(number))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("#%d: %w", number, ErrAbsent)
	}
	return raw, err
}

// Numbers lists the threads the spool holds, in ascending order.
func (s *Spool) Numbers() ([]int, error) {
	var numbers []int
	root := filepath.Join(s.dir, threadsDir)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}

		// A file that is not named after a number is not a thread.
		name, ok := strings.CutSuffix(entry.Name(), threadExtension)
		if !ok {
			return nil
		}
		number, err := strconv.Atoi(name)
		if err != nil {
			return nil
		}
		numbers = append(numbers, number)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("list spool: %w", err)
	}
	slices.Sort(numbers)
	return numbers, nil
}

// Watermark returns the instant up to which the spool has seen every
// update, and false when no run has completed yet.
func (s *Spool) Watermark() (time.Time, bool, error) {
	raw, err := os.ReadFile(s.Path(stateFile))
	if errors.Is(err, fs.ErrNotExist) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	var stored state
	if err := json.Unmarshal(raw, &stored); err != nil {
		return time.Time{}, false, fmt.Errorf("read %s: %w", stateFile, err)
	}
	return stored.Watermark, !stored.Watermark.IsZero(), nil
}

// SetWatermark records that the spool has seen every update up to mark.
func (s *Spool) SetWatermark(mark time.Time) error {
	raw, err := json.MarshalIndent(state{Watermark: mark.UTC()}, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomically(s.Path(stateFile), append(raw, '\n'))
}

// writeAtomically writes a file so that a reader sees the old content or
// the new, never a part of the new.
func writeAtomically(path string, content []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, content, fileMode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
