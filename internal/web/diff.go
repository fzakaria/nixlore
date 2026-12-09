package web

import "strings"

// lineKind is what a line of a diff is. The value is the CSS class the
// line is drawn with.
type lineKind string

const (
	lineMeta     lineKind = "meta"
	lineHunk     lineKind = "hunk"
	lineAddition lineKind = "add"
	lineDeletion lineKind = "del"
	lineContext  lineKind = "ctx"
)

const (
	// fileHeaderPrefix starts the line that opens the diff of one file.
	fileHeaderPrefix = "diff --git a/"

	// fileHeaderSeparator sits between the old and the new name there.
	fileHeaderSeparator = " b/"

	// messageSeparator is the line git puts between the commit message
	// and the diffstat.
	messageSeparator = "---\n"

	// hunkPrefix starts a hunk header.
	hunkPrefix = "@@"

	// inlineHunkLimit is how many lines of a hunk are shown under a
	// comment on the diff. GitHub gives the hunk from its start down to
	// the line commented on, so the last lines are the relevant ones.
	inlineHunkLimit = 8
)

// diffLine is one line of a diff.
type diffLine struct {
	Kind lineKind
	Text string
}

// diffFile is the diff of one file.
type diffFile struct {
	Path string

	// Lines are the lines after the "diff --git" line.
	Lines []diffLine

	Additions int
	Deletions int
}

// parsedPatch is the body of a patch mail, taken apart.
type parsedPatch struct {
	// Message is the commit message after its subject.
	Message string

	// Stat is the diffstat, as git wrote it.
	Stat string

	Files []diffFile
}

// Size is the number of lines the patch shows, which decides whether the
// page opens it.
func (p parsedPatch) Size() int {
	size := 0
	for _, file := range p.Files {
		size += len(file.Lines)
	}
	return size
}

// parsePatch takes the body of a patch mail apart. The body is what git
// format-patch writes after the headers: the rest of the commit message,
// a separator, the diffstat, and the diff.
func parsePatch(body string) parsedPatch {
	var parsed parsedPatch

	// Everything before the first file header is message and diffstat.
	preamble, diff := body, ""
	if strings.HasPrefix(body, fileHeaderPrefix) {
		preamble, diff = "", body
	} else if start := strings.Index(body, "\n"+fileHeaderPrefix); start >= 0 {
		preamble, diff = body[:start+1], body[start+1:]
	}

	// The last separator of the preamble divides message from diffstat.
	// A commit message may itself hold a "---" line.
	switch separator := strings.LastIndex("\n"+preamble, "\n"+messageSeparator); {
	case separator < 0:
		parsed.Message = strings.TrimSpace(preamble)
	default:
		parsed.Message = strings.TrimSpace(preamble[:separator])
		parsed.Stat = strings.TrimRight(preamble[separator+len(messageSeparator):], "\n")
	}

	// Each "diff --git" line opens a file.
	for line := range strings.SplitSeq(strings.TrimRight(diff, "\n"), "\n") {
		if path, ok := fileHeaderPath(line); ok {
			parsed.Files = append(parsed.Files, diffFile{Path: path})
			continue
		}
		if len(parsed.Files) == 0 {
			continue
		}
		file := &parsed.Files[len(parsed.Files)-1]
		classified := classify(line, len(file.Lines) > 0 && seenHunk(file.Lines))
		file.Lines = append(file.Lines, classified)
		switch classified.Kind {
		case lineAddition:
			file.Additions++
		case lineDeletion:
			file.Deletions++
		}
	}
	return parsed
}

// seenHunk says whether the lines of a file have reached its first hunk.
// Before the first hunk, a line that starts with "+" or "-" is the "+++"
// or "---" of the file header.
func seenHunk(lines []diffLine) bool {
	for _, line := range lines {
		if line.Kind == lineHunk {
			return true
		}
	}
	return false
}

// fileHeaderPath returns the file a "diff --git a/x b/x" line names.
func fileHeaderPath(line string) (string, bool) {
	if !strings.HasPrefix(line, fileHeaderPrefix) {
		return "", false
	}
	separator := strings.LastIndex(line, fileHeaderSeparator)
	if separator < 0 {
		return "", false
	}
	return line[separator+len(fileHeaderSeparator):], true
}

// classify says what kind of line a line of a file's diff is. inHunks is
// false for the lines between the file header and the first hunk.
func classify(line string, inHunks bool) diffLine {
	switch {
	case strings.HasPrefix(line, hunkPrefix):
		return diffLine{Kind: lineHunk, Text: line}
	case !inHunks:
		return diffLine{Kind: lineMeta, Text: line}
	case strings.HasPrefix(line, "+"):
		return diffLine{Kind: lineAddition, Text: line}
	case strings.HasPrefix(line, "-"):
		return diffLine{Kind: lineDeletion, Text: line}
	default:
		return diffLine{Kind: lineContext, Text: line}
	}
}

// hunkLines classifies the lines of one hunk, as GitHub gives it for a
// comment on the diff: a hunk header and the lines under it, down to the
// line commented on. A long hunk keeps its header and its last lines.
func hunkLines(hunk string) []diffLine {
	if strings.TrimSpace(hunk) == "" {
		return nil
	}
	var lines []diffLine
	for line := range strings.SplitSeq(strings.TrimRight(hunk, "\n"), "\n") {
		lines = append(lines, classify(line, true))
	}

	// A hunk short enough is shown whole.
	hasHeader := lines[0].Kind == lineHunk
	limit := inlineHunkLimit
	if hasHeader {
		limit++
	}
	if len(lines) <= limit {
		return lines
	}

	tail := lines[len(lines)-inlineHunkLimit:]
	if !hasHeader {
		return tail
	}
	return append([]diffLine{lines[0]}, tail...)
}
