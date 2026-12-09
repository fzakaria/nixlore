package web

import "testing"

// patchBody is what git format-patch writes after the subject of a commit
// that changes one file and adds another.
const patchBody = `Naive bump.

Second paragraph.
---
 pkgs/hello/default.nix | 2 +-
 pkgs/hello/extra.nix   | 1 +
 2 files changed, 2 insertions(+), 1 deletion(-)
 create mode 100644 pkgs/hello/extra.nix

diff --git a/pkgs/hello/default.nix b/pkgs/hello/default.nix
index 3367afd..3e75765 100644
--- a/pkgs/hello/default.nix
+++ b/pkgs/hello/default.nix
@@ -1,3 +1,3 @@
 {
-  version = "2.12";
+  version = "2.13";
 }
diff --git a/pkgs/hello/extra.nix b/pkgs/hello/extra.nix
new file mode 100644
index 0000000..1fdb34c
--- /dev/null
+++ b/pkgs/hello/extra.nix
@@ -0,0 +1 @@
+more
`

// TestParsePatch checks that a patch body splits into the commit message,
// the diffstat and one section per file, and that every line of a file
// knows what kind of line it is. It parses patchBody.
func TestParsePatch(t *testing.T) {
	parsed := parsePatch(patchBody)

	if parsed.Message != "Naive bump.\n\nSecond paragraph." {
		t.Errorf("message = %q", parsed.Message)
	}
	if parsed.Stat == "" || parsed.Stat[0] != ' ' {
		t.Errorf("stat = %q", parsed.Stat)
	}
	if len(parsed.Files) != 2 {
		t.Fatalf("got %d files", len(parsed.Files))
	}

	// The first file: one line removed, one added, two of context.
	first := parsed.Files[0]
	if first.Path != "pkgs/hello/default.nix" || first.Additions != 1 || first.Deletions != 1 {
		t.Errorf("first file = %s +%d -%d", first.Path, first.Additions, first.Deletions)
	}
	var kinds []lineKind
	for _, line := range first.Lines {
		kinds = append(kinds, line.Kind)
	}
	want := []lineKind{lineMeta, lineMeta, lineMeta, lineHunk, lineContext, lineDeletion, lineAddition, lineContext}
	if len(kinds) != len(want) {
		t.Fatalf("first file has kinds %v", kinds)
	}
	for index := range want {
		if kinds[index] != want[index] {
			t.Errorf("line %d is %q, want %q", index, kinds[index], want[index])
		}
	}

	// The second file is new, and "--- /dev/null" is not a deletion.
	second := parsed.Files[1]
	if second.Path != "pkgs/hello/extra.nix" || second.Additions != 1 || second.Deletions != 0 {
		t.Errorf("second file = %s +%d -%d", second.Path, second.Additions, second.Deletions)
	}
}

// TestParsePatchWithoutMessage checks a commit whose message is only its
// subject: the body starts at the separator and the message is empty.
func TestParsePatchWithoutMessage(t *testing.T) {
	parsed := parsePatch("---\n a | 1 +\n\ndiff --git a/a b/a\n@@ -0,0 +1 @@\n+a\n")
	if parsed.Message != "" {
		t.Errorf("message = %q", parsed.Message)
	}
	if len(parsed.Files) != 1 || parsed.Files[0].Additions != 1 {
		t.Errorf("files = %+v", parsed.Files)
	}
}

// TestHunkLines checks the hunk a comment on the diff quotes: a header
// followed by lines, with no file header before it.
func TestHunkLines(t *testing.T) {
	lines := hunkLines("@@ -1,2 +1,2 @@\n-old\n+new\n same")
	want := []lineKind{lineHunk, lineDeletion, lineAddition, lineContext}
	if len(lines) != len(want) {
		t.Fatalf("got %d lines", len(lines))
	}
	for index := range want {
		if lines[index].Kind != want[index] {
			t.Errorf("line %d is %q, want %q", index, lines[index].Kind, want[index])
		}
	}
}

// TestHunkTail checks that a long hunk under a comment on the diff keeps
// its header and only its last lines, which are the lines the comment is
// about. It builds a hunk longer than the limit.
func TestHunkTail(t *testing.T) {
	hunk := "@@ -1,40 +1,40 @@"
	for range inlineHunkLimit + 5 {
		hunk += "\n context"
	}
	hunk += "\n+the line commented on"

	lines := hunkLines(hunk)
	if len(lines) != inlineHunkLimit+1 {
		t.Fatalf("got %d lines, want the header and %d more", len(lines), inlineHunkLimit)
	}
	if lines[0].Kind != lineHunk {
		t.Errorf("first line is %q, want the hunk header", lines[0].Kind)
	}
	if last := lines[len(lines)-1]; last.Kind != lineAddition || last.Text != "+the line commented on" {
		t.Errorf("last line = %+v", last)
	}
}
