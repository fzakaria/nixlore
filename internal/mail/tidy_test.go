package mail

import "testing"

// TestTidy checks what happens to the HTML that GitHub lets people mix
// into Markdown: comments disappear, the common tags become the Markdown
// that means the same, and code is left exactly as written. Each case is
// one body and the text it has to become.
func TestTidy(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "a comment of the pull request template goes, with the gap it leaves",
			in:   "## Things done\n\n<!-- Please check what applies.\nNote that these are not hard requirements. -->\n\n- [x] built",
			want: "## Things done\n\n- [x] built",
		},
		{
			name: "details and summary keep their text, and a list gets its own paragraph",
			in:   "<details><summary>:white_check_mark: 1 package built:</summary><ul>\n<li>qmapshack</li>\n</ul></details>",
			want: ":white_check_mark: 1 package built:\n\n- qmapshack",
		},
		{
			name: "bold, italic, code and line breaks become Markdown",
			in:   "<b>Checks done</b><br><em>all</em> of <code>them</code><br/>and <strong>more</strong>",
			want: "**Checks done**\n*all* of `them`\nand **more**",
		},
		{
			name: "a link keeps its text and its address",
			in:   `see <a href="https://example.org/log">the log</a>.`,
			want: "see the log <https://example.org/log>.",
		},
		{
			name: "an image becomes its address",
			in:   `<img width="400" alt="shot" src="https://example.org/a.png" />`,
			want: "https://example.org/a.png",
		},
		{
			name: "a fenced code block is not touched",
			in:   "before <b>x</b>\n```html\n<b>kept</b> <!-- kept -->\n```\nafter <b>y</b>",
			want: "before **x**\n```html\n<b>kept</b> <!-- kept -->\n```\nafter **y**",
		},
		{
			name: "a tag that is not on the list stays",
			in:   "a <table> and List<String> and 1 < 2 > 0",
			want: "a <table> and List<String> and 1 < 2 > 0",
		},
	}
	for _, c := range cases {
		if got := tidy(c.in); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}
