package patch

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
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
