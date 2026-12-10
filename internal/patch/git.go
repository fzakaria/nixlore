// Package patch turns a commit into the text of a patch mail by asking git.
//
// GitHub's API describes a pull request's commits but not their diffs, and
// asking GitHub for one patch per request does not scale to a repository
// with half a million pull requests. A local clone that holds
// refs/pull/N/head has every commit the archive needs.
package patch

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/mail"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

var (
	// ErrMissing says the repository does not hold the commit.
	ErrMissing = errors.New("commit is not in the repository")

	// ErrMerge says the commit is a merge, which has no patch of its own.
	ErrMerge = errors.New("commit is a merge")
)

const (
	// DefaultMaxBytes is the size past which a patch loses its hunks. A
	// lockfile update or a treewide change can be megabytes, and a list
	// that carried them whole would spend most of its disk on them.
	DefaultMaxBytes = 256 * 1024

	// DefaultMaxFiles is the number of changed files past which a commit
	// is not turned into a diff at all. The largest commits of nixpkgs
	// that anyone reads as a patch touch a few hundred files. A commit
	// far over that is a reformat of the tree, or the first commit of a
	// repository without shared history, which adds every file there is.
	DefaultMaxFiles = 2000

	// subjectPrefix is what git format-patch puts before a subject.
	subjectPrefix = "[PATCH] "

	// diffHeaderPrefix starts the line that names the file of a diff.
	diffHeaderPrefix = "diff --git a/"

	// diffHeaderSeparator sits between the old and the new name in that line.
	diffHeaderSeparator = " b/"

	// mboxSeparatorPrefix starts the first line of format-patch output,
	// which is an mbox separator and not a header.
	mboxSeparatorPrefix = "From "

	// fieldsOfSingleParent is how many IDs "git rev-list --parents" prints
	// for a commit with one parent: the commit and the parent. A merge
	// prints more.
	fieldsOfSingleParent = 2

	// tooManyFilesNotice is the body, after the commit message, of a
	// patch whose commit changes more files than the limit.
	tooManyFilesNotice = "---\n[nixlore: this commit changes %d files, too many to show as a patch.]\n"

	// truncationNotice replaces the hunks of a patch over the size limit.
	truncationNotice = "[nixlore: this patch is %d bytes, so its hunks are left out. The file headers below are complete.]\n\n"
)

// Author is the author of a commit as git records it.
type Author struct {
	Name  string
	Email string
}

// Patch is one commit in the form of a patch mail.
type Patch struct {
	OID     string
	Author  Author
	Date    time.Time
	Subject string

	// Body is everything after the subject: the rest of the commit
	// message, the diffstat and the diff.
	Body string

	// Paths are the files the diff touches, in the order of the diff.
	Paths []string

	// Truncated says the diff was over the size limit and Body holds
	// its file headers without their hunks.
	Truncated bool
}

// Git reads patches from a git repository.
type Git struct {
	// Dir is the repository, bare or not.
	Dir string

	// MaxBytes is the size past which a patch loses its hunks. Zero
	// means DefaultMaxBytes.
	MaxBytes int

	// MaxFiles is the number of changed files past which a commit is
	// not turned into a diff. Zero means DefaultMaxFiles.
	MaxFiles int
}

// lazyFetch says whether a git command may fetch an object the repository
// lacks from a promisor remote.
//
// The repository may be a partial clone without file contents. git then
// fetches a missing object on demand, and for that fetch tells the remote
// nothing of what the repository already holds. For a file that is the
// file alone. For a commit it is the commit with all of its history, which
// for nixpkgs is seven million objects, so only the command that needs
// file contents may fetch on demand.
type lazyFetch int

const (
	// lazyFetchOff makes a missing object an error.
	lazyFetchOff lazyFetch = iota

	// lazyFetchFiles lets git fetch the file contents a patch needs.
	lazyFetchFiles
)

const (
	// batchCheckMissing is what "git cat-file --batch-check" writes
	// after the ID of an object the repository lacks.
	batchCheckMissing = "missing"

	// rawDiffPrefix starts a line of a raw diff, and rawDiffFields is
	// how many fields such a line has before its path.
	rawDiffPrefix = ":"
	rawDiffFields = 5

	// submoduleMode is the file mode of a submodule.
	submoduleMode = "160000"

	// packDirectory is where a repository keeps its pack files, and
	// packPattern matches them.
	packDirectory = "objects/pack"
	packPattern   = "*.pack"

	// geometricFactor is how much larger each pack is than the next
	// after a geometric repack, which is git's own suggestion.
	geometricFactor = "2"

	// DefaultMaxPacks is the number of pack files past which a
	// repository is compacted.
	DefaultMaxPacks = 50
)

// noLazyFetchSetting is the environment setting that stops git from
// fetching missing objects on demand.
const noLazyFetchSetting = "GIT_NO_LAZY_FETCH=1"

// run runs git in the repository, with no fetching on demand, and returns
// what git wrote to stdout.
func (g Git) run(args ...string) ([]byte, error) {
	return g.runWith(lazyFetchOff, args...)
}

// runWith runs git in the repository and returns what git wrote to stdout.
func (g Git) runWith(lazy lazyFetch, args ...string) ([]byte, error) {
	return g.runInput(lazy, nil, args...)
}

// runInput runs git in the repository with the given lines on its stdin,
// and returns what git wrote to stdout.
func (g Git) runInput(lazy lazyFetch, lines []string, args ...string) ([]byte, error) {
	command := exec.Command("git", append([]string{"-C", g.Dir}, args...)...)
	if len(lines) > 0 {
		command.Stdin = strings.NewReader(strings.Join(lines, "\n") + "\n")
	}
	if lazy == lazyFetchOff {
		command.Env = append(os.Environ(), noLazyFetchSetting)
	}
	var stderr bytes.Buffer
	command.Stderr = &stderr
	output, err := command.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return output, nil
}

// Has says whether the repository holds the commit.
func (g Git) Has(oid string) bool {
	_, err := g.run("cat-file", "-e", oid+"^{commit}")
	return err == nil
}

// FetchPulls fetches the heads of pull requests from the remote in one
// round trip, so the commits of those pull requests are in the repository
// afterwards. A pull request whose head the remote no longer has makes the
// whole fetch fail, so on failure each head is fetched alone and the
// errors of those that still fail are returned together.
func (g Git) FetchPulls(remote string, numbers []int) error {
	if len(numbers) == 0 {
		return nil
	}
	arguments := []string{"fetch", "--quiet", "--no-tags", remote}
	for _, number := range numbers {
		arguments = append(arguments, pullRefspec(number))
	}
	if _, err := g.run(arguments...); err == nil || len(numbers) == 1 {
		return err
	}

	// One bad head spoiled the batch. Fetch the heads one at a time.
	var failures []error
	for _, number := range numbers {
		if _, err := g.run("fetch", "--quiet", "--no-tags", remote, pullRefspec(number)); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

// held asks the repository which of the objects it holds, in one git
// process, and returns those it holds and those it lacks.
func (g Git) held(oids []string) (present, absent []string, err error) {
	if len(oids) == 0 {
		return nil, nil, nil
	}
	output, err := g.runInput(lazyFetchOff, oids, "cat-file", "--batch-check")
	if err != nil {
		return nil, nil, err
	}

	// One line per object: its ID, then its type and size, or "missing".
	for line := range strings.SplitSeq(strings.TrimSpace(string(output)), "\n") {
		oid, rest, _ := strings.Cut(line, " ")
		if rest == batchCheckMissing {
			absent = append(absent, oid)
			continue
		}
		present = append(present, oid)
	}
	return present, absent, nil
}

// rawChange is the content of one changed file before and after a commit,
// as two object IDs. A side that has no content to fetch is empty: the
// file did not exist on that side, or is a submodule, whose ID names a
// commit of another repository.
type rawChange [2]string

// rawDiffs returns, for each of the commits, the files the commit changes
// against its first parent. A commit without a parent changes every file
// it holds. git reads only trees for a raw diff, so rawDiffs works in a
// repository without file contents.
func (g Git) rawDiffs(commits []string) (map[string][]rawChange, error) {
	raw, err := g.runInput(lazyFetchOff, commits, "diff-tree", "--stdin", "--root", "-r", "--raw", "--no-renames", "--no-abbrev")
	if err != nil {
		return nil, err
	}

	// The output is the ID of a commit on a line of its own, then one
	// line per changed file:
	// ":<old mode> <new mode> <old ID> <new ID> <status>\t<path>"
	changes := map[string][]rawChange{}
	current := ""
	for line := range strings.SplitSeq(string(raw), "\n") {
		if !strings.HasPrefix(line, rawDiffPrefix) {
			current = strings.TrimSpace(line)
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < rawDiffFields || current == "" {
			continue
		}
		modes := [2]string{strings.TrimPrefix(fields[0], rawDiffPrefix), fields[1]}
		change := rawChange{fields[2], fields[3]}
		for side := range change {
			hasContent := modes[side] != submoduleMode && strings.Trim(change[side], "0") != ""
			if !hasContent {
				change[side] = ""
			}
		}
		changes[current] = append(changes[current], change)
	}
	return changes, nil
}

// Prefetch fetches from the remote, in one round trip, the file contents
// that the patches of the commits need and the repository lacks. Commits
// the repository does not hold are passed over.
//
// In a partial clone git fetches missing file contents when a patch is
// made, one round trip per commit, which takes longer than everything
// else a conversion does. After a prefetch the patches need no fetch. In
// a repository that holds everything, a prefetch fetches nothing.
func (g Git) Prefetch(remote string, oids []string) error {
	commits, _, err := g.held(oids)
	if err != nil || len(commits) == 0 {
		return err
	}

	// The raw diff of a commit names the contents of every file the
	// commit changes, before and after. A commit over the limit on
	// files gets no patch, so its contents are not fetched.
	changes, err := g.rawDiffs(commits)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	var blobs []string
	for _, commit := range commits {
		if len(changes[commit]) > g.maxFiles() {
			continue
		}
		for _, change := range changes[commit] {
			for _, oid := range change {
				if oid == "" || seen[oid] {
					continue
				}
				seen[oid] = true
				blobs = append(blobs, oid)
			}
		}
	}

	_, missing, err := g.held(blobs)
	if err != nil || len(missing) == 0 {
		return err
	}

	// The fetch names the contents by ID and tells the remote nothing of
	// what the repository holds: a file's content has no history to
	// leave out, and working out what to say takes git longer than the
	// fetch does.
	_, err = g.runInput(lazyFetchOff, missing,
		"-c", "fetch.negotiationAlgorithm=noop",
		"fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--filter=blob:none", "--stdin", remote)
	return err
}

// Compact merges the pack files of the repository when there are more of
// them than maxPacks.
//
// Every fetch from a promisor remote leaves a pack file, however small,
// and git opens all of them for every command. A geometric repack merges
// the small ones and leaves a large one alone, so it costs little when
// run often, and it keeps the packs marked as coming from the promisor.
func (g Git) Compact(maxPacks int) error {
	// The pack files are in the repository's object directory, which is
	// in a different place for a bare repository.
	located, err := g.run("rev-parse", "--path-format=absolute", "--git-path", packDirectory)
	if err != nil {
		return err
	}
	packs, err := filepath.Glob(filepath.Join(strings.TrimSpace(string(located)), packPattern))
	if err != nil || len(packs) <= maxPacks {
		return err
	}
	_, err = g.run("repack", "--geometric="+geometricFactor, "-d", "--write-midx", "--quiet")
	return err
}

// pullRefspec is the refspec that copies the head of a pull request under
// the same name GitHub gives it.
func pullRefspec(number int) string {
	ref := "refs/pull/" + strconv.Itoa(number) + "/head"
	return "+" + ref + ":" + ref
}

// Patch returns the commit as a patch. It returns ErrMissing for a commit
// the repository does not hold and ErrMerge for a merge commit.
func (g Git) Patch(oid string) (*Patch, error) {
	if !g.Has(oid) {
		return nil, fmt.Errorf("%s: %w", oid, ErrMissing)
	}

	// A merge is told apart by its parents. format-patch would skip the
	// merge and write the patch of the commit before it instead.
	parents, err := g.run("rev-list", "--parents", "--max-count=1", oid)
	if err != nil {
		return nil, err
	}
	if len(strings.Fields(string(parents))) > fieldsOfSingleParent {
		return nil, fmt.Errorf("%s: %w", oid, ErrMerge)
	}

	// A commit that changes too many files is written as its message
	// alone. git reads only trees to count the files, and "show" with
	// the mail format writes what format-patch writes before the diff.
	changes, err := g.rawDiffs([]string{oid})
	if err != nil {
		return nil, err
	}
	files := len(changes[oid])
	tooManyFiles := files > g.maxFiles()
	arguments := []string{"format-patch", "-1", "--stdout", "--no-signature", "--no-renames", oid}
	if tooManyFiles {
		arguments = []string{"show", "--no-patch", "--format=email", oid}
	}

	// format-patch writes the commit as one mail. The commit and its
	// parent are in the repository, so all git can lack is the content
	// of the files the commit changes.
	output, err := g.runWith(lazyFetchFiles, arguments...)
	if err != nil {
		return nil, err
	}

	// The first line is an mbox separator. The rest parses as a mail.
	if bytes.HasPrefix(output, []byte(mboxSeparatorPrefix)) {
		_, output, _ = bytes.Cut(output, []byte("\n"))
	}
	message, err := mail.ReadMessage(bytes.NewReader(output))
	if err != nil {
		return nil, fmt.Errorf("%s: parse format-patch output: %w", oid, err)
	}
	body, err := io.ReadAll(message.Body)
	if err != nil {
		return nil, fmt.Errorf("%s: read format-patch output: %w", oid, err)
	}

	found := &Patch{OID: oid}
	found.Subject = strings.TrimPrefix(decodeHeader(message.Header.Get("Subject")), subjectPrefix)
	switch {
	case tooManyFiles:
		// The files are not named: a commit that touches everything
		// would answer every search by file.
		found.Body = strings.TrimRight(string(body), "\n") + "\n" + fmt.Sprintf(tooManyFilesNotice, files)
		found.Truncated = true
	default:
		found.Paths = paths(string(body))
		found.Body = limit(string(body), g.maxBytes())
		found.Truncated = len(body) > g.maxBytes()
	}

	// A date git cannot be parsed back from is left zero; the converter
	// dates a patch by its pull request anyway.
	if date, err := message.Header.Date(); err == nil {
		found.Date = date
	}

	// A commit whose author line does not parse keeps the raw text as a name.
	from := message.Header.Get("From")
	address, err := mail.ParseAddress(from)
	if err != nil {
		found.Author = Author{Name: decodeHeader(from)}
		return found, nil
	}
	found.Author = Author{Name: address.Name, Email: address.Address}
	return found, nil
}

// maxFiles is the limit on changed files that is in force.
func (g Git) maxFiles() int {
	if g.MaxFiles > 0 {
		return g.MaxFiles
	}
	return DefaultMaxFiles
}

// maxBytes is the size limit in force.
func (g Git) maxBytes() int {
	if g.MaxBytes > 0 {
		return g.MaxBytes
	}
	return DefaultMaxBytes
}

// decodeHeader decodes the RFC 2047 encoded words of a header value, and
// returns the value unchanged when it does not decode.
func decodeHeader(value string) string {
	decoded, err := new(mime.WordDecoder).DecodeHeader(value)
	if err != nil {
		return value
	}
	return decoded
}

// paths lists the files a diff touches, from its "diff --git" lines.
func paths(body string) []string {
	var found []string
	for line := range strings.SplitSeq(body, "\n") {
		path, ok := diffPath(line)
		if !ok {
			continue
		}
		found = append(found, path)
	}
	return found
}

// diffPath returns the file a "diff --git a/x b/x" line names. A name git
// had to quote, because it holds unusual bytes, is not recognized.
func diffPath(line string) (string, bool) {
	if !strings.HasPrefix(line, diffHeaderPrefix) {
		return "", false
	}
	separator := strings.LastIndex(line, diffHeaderSeparator)
	if separator < 0 {
		return "", false
	}
	return line[separator+len(diffHeaderSeparator):], true
}

// limit returns the body unchanged when it fits in max bytes. Otherwise it
// keeps the commit message and the diffstat, then one header line per
// file, and leaves out the hunks. The file headers are what public-inbox
// indexes for a search by file name, so an oversized patch is still found.
func limit(body string, max int) string {
	if len(body) <= max {
		return body
	}

	// Everything before the first file header is message and diffstat.
	start := strings.Index(body, "\n"+diffHeaderPrefix)
	if start < 0 {
		return body[:max]
	}
	var kept strings.Builder
	kept.WriteString(body[:start+1])
	fmt.Fprintf(&kept, truncationNotice, len(body))

	// File headers are added while they fit. A treewide change can have
	// more of them than the limit holds.
	for line := range strings.SplitSeq(body[start+1:], "\n") {
		if !strings.HasPrefix(line, diffHeaderPrefix) {
			continue
		}
		if kept.Len()+len(line)+1 > max {
			break
		}
		kept.WriteString(line)
		kept.WriteString("\n")
	}

	// The message and diffstat alone can exceed the limit.
	result := kept.String()
	if len(result) > max {
		return result[:max]
	}
	return result
}
