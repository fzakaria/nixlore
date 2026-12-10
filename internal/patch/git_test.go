package patch

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// repository is a git repository in a temporary directory that the tests
// commit to.
type repository struct {
	t   *testing.T
	dir string
}

// newRepository makes an empty repository with a fixed identity, so a
// commit's author does not depend on the machine.
func newRepository(t *testing.T) *repository {
	t.Helper()
	repo := &repository{t: t, dir: t.TempDir()}
	repo.git("init", "--quiet", "--initial-branch=main")
	return repo
}

// git runs one git command in the repository and returns what it printed.
func (r *repository) git(args ...string) string {
	r.t.Helper()
	command := exec.Command("git", args...)
	command.Dir = r.dir
	command.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Zoë Müller",
		"GIT_AUTHOR_EMAIL=zoe@example.org",
		"GIT_AUTHOR_DATE=2026-12-09T10:00:00Z",
		"GIT_COMMITTER_NAME=Committer",
		"GIT_COMMITTER_EMAIL=committer@example.org",
		"GIT_COMMITTER_DATE=2026-12-09T11:00:00Z",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
	)
	output, err := command.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, output)
	}
	return strings.TrimSpace(string(output))
}

// commit writes the files, commits them with the message, and returns the
// commit's ID.
func (r *repository) commit(message string, files map[string]string) string {
	r.t.Helper()
	for name, content := range files {
		path := filepath.Join(r.dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			r.t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			r.t.Fatal(err)
		}
	}
	r.git("add", "--all")
	r.git("commit", "--quiet", "--message", message)
	return r.git("rev-parse", "HEAD")
}

// TestGitPatch checks that a commit comes back as its subject, its author,
// the files it touches, and a body that holds the rest of the commit
// message and the diff. It commits to a temporary repository and reads
// the commit back through Git.
func TestGitPatch(t *testing.T) {
	repo := newRepository(t)
	repo.commit("first", map[string]string{"pkgs/hello/default.nix": "old\n"})
	oid := repo.commit("hello: 2.12 -> 2.13\n\nNaïve bump.", map[string]string{
		"pkgs/hello/default.nix": "new\n",
		"pkgs/hello/extra.nix":   "more\n",
	})

	got, err := Git{Dir: repo.dir}.Patch(oid)
	if err != nil {
		t.Fatal(err)
	}

	// The headers of the patch mail become fields, decoded.
	if got.Subject != "hello: 2.12 -> 2.13" {
		t.Errorf("subject = %q", got.Subject)
	}
	if got.Author.Name != "Zoë Müller" || got.Author.Email != "zoe@example.org" {
		t.Errorf("author = %+v", got.Author)
	}

	// The body starts with the commit message and holds the diff.
	if !strings.HasPrefix(got.Body, "Naïve bump.\n---\n") {
		t.Errorf("body does not start with the commit message: %q", got.Body)
	}
	if !strings.Contains(got.Body, "\n-old\n+new\n") {
		t.Errorf("body has no diff: %q", got.Body)
	}
	wantPaths := "pkgs/hello/default.nix pkgs/hello/extra.nix"
	if strings.Join(got.Paths, " ") != wantPaths {
		t.Errorf("paths = %v", got.Paths)
	}
}

// TestGitPatchTooLarge checks that a patch over the size limit keeps its
// file headers, so a search by file name still finds it, and drops its
// hunks. It commits a file larger than a small limit.
func TestGitPatchTooLarge(t *testing.T) {
	repo := newRepository(t)
	oid := repo.commit("big: add lockfile", map[string]string{
		"big.lock": strings.Repeat("a line of a lockfile\n", 200),
	})

	const limit = 1024
	got, err := Git{Dir: repo.dir, MaxBytes: limit}.Patch(oid)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Body, "diff --git a/big.lock b/big.lock\n") {
		t.Errorf("body lost the file header: %q", got.Body)
	}
	if strings.Contains(got.Body, "+a line of a lockfile") {
		t.Error("body kept the hunks")
	}
	if !strings.Contains(got.Body, "hunks are left out") {
		t.Errorf("body does not say the hunks are missing: %q", got.Body)
	}
	if !got.Truncated {
		t.Error("the patch does not say it was truncated")
	}
	if len(got.Body) > limit {
		t.Errorf("body is %d bytes, over the limit of %d", len(got.Body), limit)
	}
}

// TestGitPatchUnavailable checks the two commits that have no patch: one
// the repository does not hold, and a merge. It asks for an ID that does
// not exist and for a merge commit made in the test.
func TestGitPatchUnavailable(t *testing.T) {
	repo := newRepository(t)
	repo.commit("base", map[string]string{"a": "a\n"})

	// A commit the repository never saw.
	const absent = "0123456789012345678901234567890123456789"
	if _, err := (Git{Dir: repo.dir}).Patch(absent); !errors.Is(err, ErrMissing) {
		t.Errorf("absent commit: err = %v, want ErrMissing", err)
	}

	// A merge of two branches that each add a file.
	repo.git("checkout", "--quiet", "-b", "side")
	repo.commit("side", map[string]string{"b": "b\n"})
	repo.git("checkout", "--quiet", "main")
	repo.commit("main", map[string]string{"c": "c\n"})
	repo.git("merge", "--quiet", "--no-ff", "--message", "merge side", "side")
	merge := repo.git("rev-parse", "HEAD")
	if _, err := (Git{Dir: repo.dir}).Patch(merge); !errors.Is(err, ErrMerge) {
		t.Errorf("merge commit: err = %v, want ErrMerge", err)
	}
}

// TestFetchPulls checks that the heads of pull requests are fetched from
// a remote, and that a head the remote does not have fails only itself.
// The remote is a second temporary repository with one refs/pull/N/head.
func TestFetchPulls(t *testing.T) {
	remote := newRepository(t)
	oid := remote.commit("a pull request", map[string]string{"a": "a\n"})
	remote.git("update-ref", "refs/pull/7/head", oid)

	local := newRepository(t)
	source := Git{Dir: local.dir}
	if source.Has(oid) {
		t.Fatal("the commit is in the local repository before the fetch")
	}

	// Pull request 8 does not exist on the remote; 7 still has to arrive.
	err := source.FetchPulls(remote.dir, []int{7, 8})
	if err == nil {
		t.Error("fetching a head the remote lacks reported no error")
	}
	if !source.Has(oid) {
		t.Error("the commit of pull request 7 did not arrive")
	}
}

// newBloblessClone makes a repository that is a blobless partial clone of
// a remote, the way the archive's server keeps nixpkgs: the remote is
// the promisor "origin", and nothing has been fetched yet.
func newBloblessClone(t *testing.T, remote *repository) *repository {
	t.Helper()

	// A remote has to allow what a partial clone asks of it.
	remote.git("config", "uploadpack.allowFilter", "true")
	remote.git("config", "uploadpack.allowAnySHA1InWant", "true")

	local := newRepository(t)
	local.git("remote", "add", "origin", "file://"+remote.dir)
	local.git("config", "remote.origin.promisor", "true")
	local.git("config", "remote.origin.partialclonefilter", "blob:none")
	return local
}

// TestHasDoesNotFetch checks that asking a partial clone whether it holds
// a commit does not make git fetch the commit. git fetches a missing
// object of a partial clone on demand, without telling the remote what
// the clone already has, so one question about one commit of nixpkgs
// would download all of nixpkgs. The remote here holds a commit the
// clone never fetched.
func TestHasDoesNotFetch(t *testing.T) {
	remote := newRepository(t)
	oid := remote.commit("a pull request", map[string]string{"a": "a\n"})
	local := newBloblessClone(t, remote)
	source := Git{Dir: local.dir}

	if source.Has(oid) {
		t.Error("Has fetched a commit the repository did not hold")
	}
	if _, err := source.Patch(oid); !errors.Is(err, ErrMissing) {
		t.Errorf("Patch of a commit that was never fetched: err = %v, want ErrMissing", err)
	}
}

// TestPatchInBloblessClone checks that a patch can be made in a partial
// clone that holds the commit and none of its files: git fetches the
// files the patch needs when the patch is made. The head of a pull
// request is fetched from the promisor remote first.
func TestPatchInBloblessClone(t *testing.T) {
	remote := newRepository(t)
	remote.commit("the base", map[string]string{"a": "one\n"})
	oid := remote.commit("a pull request", map[string]string{"a": "two\n"})
	remote.git("update-ref", "refs/pull/7/head", oid)
	local := newBloblessClone(t, remote)
	source := Git{Dir: local.dir}

	if err := source.FetchPulls("origin", []int{7}); err != nil {
		t.Fatal(err)
	}
	if missing := local.git("rev-list", "--objects", "--missing=print", oid); !strings.Contains(missing, "?") {
		t.Fatal("the fetch brought the files too, so the clone is not blobless")
	}

	found, err := source.Patch(oid)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(found.Body, "-one\n+two\n") {
		t.Errorf("patch body = %q", found.Body)
	}
}

// TestPrefetch checks that the file contents the patches of several
// commits need arrive in one fetch, after which the patches can be made
// with no remote at all. Two pull requests are fetched into a blobless
// clone, their files are prefetched, and the remote is then taken away.
func TestPrefetch(t *testing.T) {
	remote := newRepository(t)
	remote.commit("the base", map[string]string{"a": "one\n", "b": "one\n"})
	first := remote.commit("first pull request", map[string]string{"a": "two\n"})
	remote.git("update-ref", "refs/pull/7/head", first)
	second := remote.commit("second pull request", map[string]string{"b": "two\n", "c": "new\n"})
	remote.git("update-ref", "refs/pull/8/head", second)
	local := newBloblessClone(t, remote)
	source := Git{Dir: local.dir}
	if err := source.FetchPulls("origin", []int{7, 8}); err != nil {
		t.Fatal(err)
	}

	// A commit the repository does not hold is passed over.
	const absent = "0123456789012345678901234567890123456789"
	if err := source.Prefetch("origin", []string{first, absent, second}); err != nil {
		t.Fatal(err)
	}

	// Without a remote, a patch can only come from what is held.
	local.git("remote", "set-url", "origin", "file:///nonexistent")
	for _, oid := range []string{first, second} {
		found, err := source.Patch(oid)
		if err != nil {
			t.Fatalf("patch of %s after the prefetch: %v", oid, err)
		}
		if !strings.Contains(found.Body, "+two\n") {
			t.Errorf("patch body = %q", found.Body)
		}
	}
}

// TestPrefetchNothingMissing checks that a repository that holds every
// file makes no fetch at all: the remote named here does not exist.
func TestPrefetchNothingMissing(t *testing.T) {
	repo := newRepository(t)
	repo.commit("the base", map[string]string{"a": "one\n"})
	oid := repo.commit("a change", map[string]string{"a": "two\n"})
	if err := (Git{Dir: repo.dir}).Prefetch("file:///nonexistent", []string{oid}); err != nil {
		t.Errorf("prefetch in a full repository: %v", err)
	}
}

// TestGitPatchTooManyFiles checks that a commit which changes more files
// than the limit is never turned into a diff: the patch keeps the commit
// message, says how many files changed, names none of them, and is marked
// truncated. A pull request made from a repository with no shared history
// has a first commit that adds every file of nixpkgs, and each such patch
// would otherwise match every search by file. The commits here change
// three files against a limit of two, once as a root commit.
func TestGitPatchTooManyFiles(t *testing.T) {
	three := map[string]string{"a": "a\n", "b": "b\n", "c": "c\n"}
	repo := newRepository(t)
	root := repo.commit("everything at once\n\nAll of it.", three)
	later := repo.commit("everything again", map[string]string{"a": "2\n", "b": "2\n", "c": "2\n"})
	source := Git{Dir: repo.dir, MaxFiles: 2}

	for _, oid := range []string{root, later} {
		got, err := source.Patch(oid)
		if err != nil {
			t.Fatal(err)
		}
		if !got.Truncated {
			t.Errorf("%s: the patch does not say it was truncated", oid)
		}
		if strings.Contains(got.Body, "diff --git") || len(got.Paths) != 0 {
			t.Errorf("%s: the patch names files: %q", oid, got.Body)
		}
		if !strings.Contains(got.Body, "changes 3 files") {
			t.Errorf("%s: body does not count the files: %q", oid, got.Body)
		}
		if got.Author.Email != "zoe@example.org" || !strings.HasPrefix(got.Subject, "everything") {
			t.Errorf("%s: author %+v, subject %q", oid, got.Author, got.Subject)
		}
	}

	// The message of the commit is kept.
	got, _ := source.Patch(root)
	if !strings.Contains(got.Body, "All of it.") {
		t.Errorf("body lost the commit message: %q", got.Body)
	}

	// A commit at the limit is a patch like any other.
	small := repo.commit("two files", map[string]string{"a": "3\n", "b": "3\n"})
	if got, err := source.Patch(small); err != nil || got.Truncated || len(got.Paths) != 2 {
		t.Errorf("a commit at the limit: %+v, %v", got, err)
	}
}

// TestPrefetchSkipsTooManyFiles checks that a prefetch does not fetch the
// files of a commit over the limit, whose patch will not be made. The
// blobless clone holds a pull request that changes three files against a
// limit of two, and after the prefetch the files are still missing.
func TestPrefetchSkipsTooManyFiles(t *testing.T) {
	remote := newRepository(t)
	remote.commit("the base", map[string]string{"a": "one\n"})
	oid := remote.commit("too much", map[string]string{"a": "two\n", "b": "two\n", "c": "two\n"})
	remote.git("update-ref", "refs/pull/7/head", oid)
	local := newBloblessClone(t, remote)
	source := Git{Dir: local.dir, MaxFiles: 2}
	if err := source.FetchPulls("origin", []int{7}); err != nil {
		t.Fatal(err)
	}
	before := local.git("rev-list", "--objects", "--missing=print", oid)

	if err := source.Prefetch("origin", []string{oid}); err != nil {
		t.Fatal(err)
	}
	if after := local.git("rev-list", "--objects", "--missing=print", oid); after != before {
		t.Error("the prefetch fetched files of a commit over the limit")
	}
}

// packFiles counts the pack files of a repository.
func packFiles(t *testing.T, repo *repository) int {
	t.Helper()
	packs, err := filepath.Glob(filepath.Join(repo.dir, ".git", "objects", "pack", "*.pack"))
	if err != nil {
		t.Fatal(err)
	}
	return len(packs)
}

// TestCompact checks that a repository with more pack files than the limit
// is packed into fewer, and stays a working partial clone: a patch whose
// files were never fetched can still be made afterwards. Every fetch from
// a promisor remote leaves a pack file, and git opens each of them for
// every command, so sixteen thousand of them made a command take a
// quarter of a second. Six pull requests are fetched one at a time here.
func TestCompact(t *testing.T) {
	remote := newRepository(t)
	remote.commit("the base", map[string]string{"a": "0\n"})
	var last string
	for number := 1; number <= 6; number++ {
		last = remote.commit("pull request", map[string]string{"a": strconv.Itoa(number) + "\n"})
		remote.git("update-ref", "refs/pull/"+strconv.Itoa(number)+"/head", last)
	}
	local := newBloblessClone(t, remote)
	source := Git{Dir: local.dir}
	for number := 1; number <= 6; number++ {
		if err := source.FetchPulls("origin", []int{number}); err != nil {
			t.Fatal(err)
		}
	}
	before := packFiles(t, local)
	if before < 6 {
		t.Fatalf("the fetches left %d pack files, want one per fetch", before)
	}

	// Under the limit nothing happens.
	if err := source.Compact(before); err != nil {
		t.Fatal(err)
	}
	if packFiles(t, local) != before {
		t.Error("a repository at the limit was repacked")
	}

	// Over the limit the pack files are merged.
	if err := source.Compact(2); err != nil {
		t.Fatal(err)
	}
	if after := packFiles(t, local); after >= before {
		t.Errorf("%d pack files before, %d after", before, after)
	}
	found, err := source.Patch(last)
	if err != nil {
		t.Fatalf("patch after compacting: %v", err)
	}
	if !strings.Contains(found.Body, "+6\n") {
		t.Errorf("patch body = %q", found.Body)
	}
}
