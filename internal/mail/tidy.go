package mail

import (
	"regexp"
	"strings"
)

// GitHub renders the HTML people mix into Markdown. A mail body is plain
// text, where the same HTML is noise: the template of a nixpkgs pull
// request alone brings two long comments, and the reports of the review
// bots are built from <details> and <li>. tidy turns the common tags into
// the Markdown that means the same and removes the comments. Tags it does
// not know stay as they are, because "<String>" in a sentence about Java
// is not HTML.

// fence starts and ends a fenced code block, whose content is never
// changed.
const fence = "```"

var (
	// htmlComment is a comment, which may span lines.
	htmlComment = regexp.MustCompile(`(?s)<!--.*?-->`)

	// anchor is a link with its text.
	anchor = regexp.MustCompile(`(?is)<a\s[^>]*?href="([^"]*)"[^>]*>(.*?)</a>`)

	// image is an image, of which only the address can be kept.
	image = regexp.MustCompile(`(?is)<img\s[^>]*?src="([^"]*)"[^>]*>`)

	// blankRun is three or more line ends in a row, which a removed
	// comment or tag leaves behind.
	blankRun = regexp.MustCompile(`\n{3,}`)

	// trailingSpace is the spaces and tabs before a line end.
	trailingSpace = regexp.MustCompile(`[ \t]+\n`)
)

// tagReplacement says what one kind of tag becomes.
type tagReplacement struct {
	pattern *regexp.Regexp
	with    string
}

// tag builds the pattern of the opening or closing tag of the names, with
// any attributes.
func tag(names string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)</?(?:` + names + `)(?:\s[^>]*)?/?>`)
}

// tagReplacements lists the tags tidy knows, in the order they are
// replaced.
var tagReplacements = []tagReplacement{
	// Emphasis and code have a Markdown spelling.
	{tag("b|strong"), "**"},
	{tag("i|em"), "*"},
	{tag("code|kbd|tt"), "`"},

	// A line break is a line end, and a list item starts a line.
	{regexp.MustCompile(`(?i)<br\s*/?>\n?`), "\n"},
	{regexp.MustCompile(`(?i)\s*<li(?:\s[^>]*)?>\s*`), "\n- "},
	{regexp.MustCompile(`(?i)\s*</li>`), ""},
	{regexp.MustCompile(`(?i)\s*</summary>\s*`), "\n"},

	// The rest only group what is inside them.
	{tag("details|summary|ul|ol|p|sub|sup|div|span|center"), ""},
}

// tidy rewrites the HTML in a Markdown text, outside of fenced code
// blocks.
func tidy(text string) string {
	// A text with no tag at all is the common case.
	if !strings.Contains(text, "<") {
		return text
	}

	// The text is split at the fences: the even parts are prose, the
	// odd parts are code.
	parts := strings.Split(text, fence)
	for index := range parts {
		isCode := index%2 == 1
		if isCode {
			continue
		}
		parts[index] = tidyProse(parts[index])
	}
	return strings.Join(parts, fence)
}

// tidyProse rewrites the HTML of a stretch of text that holds no code
// block.
func tidyProse(prose string) string {
	// Whether the stretch starts or ends at a line end is kept, so a
	// fence next to it stays on a line of its own.
	leading := strings.HasPrefix(prose, "\n")
	trailing := strings.HasSuffix(prose, "\n")

	prose = htmlComment.ReplaceAllString(prose, "")
	prose = anchor.ReplaceAllString(prose, "$2 <$1>")
	prose = image.ReplaceAllString(prose, "$1")
	for _, replacement := range tagReplacements {
		prose = replacement.pattern.ReplaceAllString(prose, replacement.with)
	}

	// Removing things leaves spaces at line ends and runs of blank
	// lines behind.
	prose = trailingSpace.ReplaceAllString(prose, "\n")
	prose = blankRun.ReplaceAllString(prose, "\n\n")
	prose = strings.Trim(prose, "\n")
	if leading {
		prose = "\n" + prose
	}
	if trailing && prose != "\n" {
		prose += "\n"
	}
	return prose
}
