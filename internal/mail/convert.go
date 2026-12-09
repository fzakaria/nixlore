package mail

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/fzakaria/nixlore/internal/patch"
	"github.com/fzakaria/nixlore/internal/thread"
)

const (
	// replyPrefix starts the subject of every reply.
	replyPrefix = "Re: "

	// quotePrefix starts every quoted line.
	quotePrefix = "> "

	// quotedHunkLines is how many lines of a hunk a comment on the diff
	// quotes. GitHub's hunk runs from the start of the hunk to the
	// commented line, so the end of the hunk is the part that matters.
	quotedHunkLines = 8

	// hunkCutMark stands for the lines of a hunk that were not quoted.
	hunkCutMark = "[...]"

	// patchSpacing separates the dates of the patches of one series, so
	// a reader that sorts by date shows them in series order.
	patchSpacing = time.Second

	// The first lines of a review, by verdict.
	approvedLine         = "Approved."
	changesRequestedLine = "Changes requested."

	// reviewedByTrailer is the trailer an approval ends in. b4 collects
	// trailers from the replies to a series and adds them to the commits.
	reviewedByTrailer = "Reviewed-by: "

	// The bodies of the messages that record a change of state.
	mergedBody            = "Merged into %s as %s.\n"
	closedPullBody        = "Closed without merging.\n"
	closedIssueBody       = "Closed.\n"
	closedNotPlannedBody  = "Closed as not planned.\n"
	closedDuplicateBody   = "Closed as a duplicate.\n"
	reopenedBody          = "Reopened.\n"
	missingCommitBody     = placeholderOpen + "commit %s is not available, so this message has no patch." + placeholderClose
	mergeCommitBody       = placeholderOpen + "commit %s is a merge and has no patch of its own." + placeholderClose
	wholePatchLine        = wholePatchPrefix + "https://github.com/%s/%s/commit/%s.patch\n"
	coverFooterSeparator  = "---\n"
	coverFooterLink       = "GitHub: %s\n"
	coverFooterBaseCommit = "base-commit: %s\n"

	// The fragments GitHub uses to link to one part of a thread.
	commentFragment       = "#issuecomment-"
	reviewFragment        = "#pullrequestreview-"
	reviewCommentFragment = "#discussion_r"
	commitPath            = "/commits/"
)

const (
	// placeholderOpen and placeholderClose surround the body of a patch
	// message that has no patch.
	placeholderOpen  = "[nixlore: "
	placeholderClose = "]\n"

	// wholePatchPrefix starts the line that says where the hunks of an
	// oversized patch are.
	wholePatchPrefix = "The whole patch: "
)

// Placeholder reads the body of a patch message. For a message that
// stands in for a commit without a patch, Placeholder returns the
// sentence that says why.
func Placeholder(body string) (string, bool) {
	text, found := strings.CutPrefix(body, placeholderOpen)
	if !found {
		return "", false
	}
	text, _, _ = strings.Cut(text, placeholderClose)
	return text, true
}

// LostHunks says whether the body of a patch message is of a patch that
// was too large to carry its hunks.
func LostHunks(body string) bool {
	return strings.HasPrefix(body, wholePatchPrefix) || strings.Contains(body, "\n"+wholePatchPrefix)
}

// PatchSource gives the patch of a commit. It returns patch.ErrMissing or
// patch.ErrMerge for a commit that has none.
type PatchSource interface {
	Patch(oid string) (*patch.Patch, error)
}

// Identities knows the mail address of some GitHub logins.
type Identities interface {
	Lookup(login string) (Address, bool)
}

// Converter turns threads into the messages of one list.
type Converter struct {
	List    List
	Patches PatchSource

	// Identities is optional. A login it does not know, and every login
	// when it is nil, writes from GitHub's noreply address.
	Identities Identities
}

// conversion is the state of converting one thread.
type conversion struct {
	Converter
	thread *thread.Thread

	// root is the Message-ID of the issue or the cover letter, and
	// rootSubject is its subject.
	root        string
	rootSubject string

	// patchByPath maps a file to the Message-ID of the last patch of
	// the series that touches the file.
	patchByPath map[string]string

	// reviewMessages holds the Message-IDs of the reviews that became
	// messages, by review ID.
	reviewMessages map[int64]string

	// reviewComments holds the IDs of all comments on the diff.
	reviewComments map[int64]bool
}

// Convert returns the messages of a thread: the issue or cover letter
// first, then the patches in series order, then every reply by date.
func (c Converter) Convert(t *thread.Thread) ([]Message, error) {
	state := &conversion{
		Converter:      c,
		thread:         t,
		root:           c.List.ThreadID(t.Number),
		patchByPath:    map[string]string{},
		reviewMessages: map[int64]string{},
		reviewComments: map[int64]bool{},
	}
	state.rootSubject = state.subject()

	// The series comes before the replies because a comment on the diff
	// replies to the patch that touches its file.
	series, err := state.series()
	if err != nil {
		return nil, err
	}
	replies := state.comments()
	replies = append(replies, state.reviews()...)
	replies = append(replies, state.events()...)

	// A stable sort keeps a review ahead of its own comments, which
	// GitHub stamps with the same instant.
	sort.SliceStable(replies, func(i, j int) bool {
		return replies[i].Date.Before(replies[j].Date)
	})

	messages := []Message{state.cover()}
	messages = append(messages, series...)
	return append(messages, replies...), nil
}

// subject is the subject of the issue or the cover letter.
func (c *conversion) subject() string {
	if c.thread.Kind != thread.KindPullRequest {
		return c.thread.Title
	}
	return SeriesPrefix(0, len(c.thread.Commits)) + " " + c.thread.Title
}

// SeriesPrefix is the "[PATCH 03/12]" of patch index in a series of total,
// padded the way git pads it.
func SeriesPrefix(index, total int) string {
	width := len(strconv.Itoa(total))
	return fmt.Sprintf("[PATCH %0*d/%d]", width, index, total)
}

// account is the login of whoever wrote something. GitHub answers no
// login for an account that was deleted, and shows such an account as its
// ghost.
func account(login string) string {
	if login == "" {
		return thread.GhostLogin
	}
	return login
}

// sender is the From address of a login.
func (c *conversion) sender(login string) Address {
	login = account(login)
	if c.Identities == nil {
		return noreply(login)
	}
	if known, ok := c.Identities.Lookup(login); ok {
		return known
	}
	return noreply(login)
}

// reply is a message under parent with the fields every reply shares.
func (c *conversion) reply(id, parent, login string, at time.Time) Message {
	references := []string{c.root}
	if parent != c.root {
		references = append(references, parent)
	}
	return Message{
		ID:         id,
		InReplyTo:  parent,
		References: references,
		From:       c.sender(login),
		Login:      account(login),
		Subject:    replyPrefix + c.rootSubject,
		Date:       at,
	}
}

// cover is the message of the issue itself, or the cover letter of the
// pull request.
func (c *conversion) cover() Message {
	var body strings.Builder
	body.WriteString(normalize(c.thread.Body))
	if body.Len() > 0 {
		body.WriteString("\n")
	}

	// The footer links back to GitHub and, for a pull request, names the
	// commit the series applies to, which b4 reads.
	body.WriteString(coverFooterSeparator)
	fmt.Fprintf(&body, coverFooterLink, c.thread.URL())
	if c.thread.BaseOID != "" {
		fmt.Fprintf(&body, coverFooterBaseCommit, c.thread.BaseOID)
	}

	return Message{
		ID:      c.root,
		From:    c.sender(c.thread.Author),
		Login:   account(c.thread.Author),
		Subject: c.rootSubject,
		Date:    c.thread.CreatedAt,
		URL:     c.thread.URL(),
		Body:    body.String(),
	}
}

// series is one message per commit of the pull request.
func (c *conversion) series() ([]Message, error) {
	total := len(c.thread.Commits)
	messages := make([]Message, 0, total)
	for position, commit := range c.thread.Commits {
		index := position + 1
		id := c.List.PatchID(c.thread.Number, commit.OID)

		// A patch is dated just after the pull request, in series order.
		message := c.reply(id, c.root, c.thread.Author, c.thread.CreatedAt.Add(time.Duration(index)*patchSpacing))
		message.URL = c.thread.URL() + commitPath + commit.OID
		message.Subject = SeriesPrefix(index, total) + " " + commit.Headline

		// A commit git cannot show keeps its place in the series.
		found, err := c.Patches.Patch(commit.OID)
		if errors.Is(err, patch.ErrMissing) {
			message.Body = fmt.Sprintf(missingCommitBody, commit.OID)
			messages = append(messages, message)
			continue
		}
		if errors.Is(err, patch.ErrMerge) {
			message.Body = fmt.Sprintf(mergeCommitBody, commit.OID)
			messages = append(messages, message)
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("patch of %s: %w", commit.OID, err)
		}

		// The patch speaks for the commit: its subject and its author.
		message.Subject = SeriesPrefix(index, total) + " " + found.Subject
		message.Body = found.Body
		if found.Truncated {
			message.Body += "\n" + fmt.Sprintf(wholePatchLine, c.thread.Owner, c.thread.Repo, commit.OID)
		}
		if found.Author.Email != "" {
			message.From = Address{Name: found.Author.Name, Addr: found.Author.Email}
		}
		for _, path := range found.Paths {
			c.patchByPath[path] = id
		}
		messages = append(messages, message)
	}
	return messages, nil
}

// comments is one message per comment on the thread.
func (c *conversion) comments() []Message {
	messages := make([]Message, 0, len(c.thread.Comments))
	for _, comment := range c.thread.Comments {
		id := c.List.objectID(c.thread.Number, commentPrefix, comment.ID)
		message := c.reply(id, c.root, comment.Author, comment.CreatedAt)
		message.URL = c.thread.URL() + commentFragment + strconv.FormatInt(comment.ID, decimal)
		message.Body = normalize(comment.Body)
		messages = append(messages, message)
	}
	return messages
}

// reviews is the messages of all reviews: one for each review that has a
// verdict or a summary, and one for each comment on the diff.
func (c *conversion) reviews() []Message {
	// Every comment on the diff is known before any is converted, so a
	// reply can tell whether the comment it answers is in the thread.
	for _, review := range c.thread.Reviews {
		for _, comment := range review.Comments {
			c.reviewComments[comment.ID] = true
		}
	}

	var messages []Message
	for _, review := range c.thread.Reviews {
		if summary, ok := c.review(review); ok {
			c.reviewMessages[review.ID] = summary.ID
			messages = append(messages, summary)
		}
		for _, comment := range review.Comments {
			messages = append(messages, c.reviewComment(review, comment))
		}
	}
	return messages
}

// review is the message of a review's verdict and summary. A review that
// has neither, because it only carries comments on the diff, has no
// message.
func (c *conversion) review(review thread.Review) (Message, bool) {
	// The verdict comes first, then the summary, then the trailer.
	var parts []string
	switch review.State {
	case thread.ReviewApproved:
		parts = append(parts, approvedLine)
	case thread.ReviewChangesRequested:
		parts = append(parts, changesRequestedLine)
	}
	if summary := strings.TrimSpace(normalize(review.Body)); summary != "" {
		parts = append(parts, summary)
	}
	if len(parts) == 0 {
		return Message{}, false
	}
	author := c.sender(review.Author)
	if review.State == thread.ReviewApproved {
		parts = append(parts, reviewedByTrailer+author.Name+" <"+author.Addr+">")
	}

	id := c.List.objectID(c.thread.Number, reviewPrefix, review.ID)
	message := c.reply(id, c.root, review.Author, review.SubmittedAt)
	message.URL = c.thread.URL() + reviewFragment + strconv.FormatInt(review.ID, decimal)
	message.Body = strings.Join(parts, "\n\n") + "\n"
	return message, true
}

// reviewComment is the message of one comment on the diff. The message
// quotes the hunk the comment is about, the way a reviewer on a mailing
// list quotes the lines of the patch.
func (c *conversion) reviewComment(review thread.Review, comment thread.ReviewComment) Message {
	id := c.List.objectID(c.thread.Number, reviewCommentPrefix, comment.ID)
	message := c.reply(id, c.reviewCommentParent(review, comment), comment.Author, comment.CreatedAt)
	message.URL = c.thread.URL() + reviewCommentFragment + strconv.FormatInt(comment.ID, decimal)
	message.Body = quoteHunk(comment.Path, comment.DiffHunk) + "\n" + normalize(comment.Body)
	return message
}

// reviewCommentParent picks the message a comment on the diff replies to:
// the comment it answers, else the patch that touches its file, else the
// message of its review, else the cover letter.
func (c *conversion) reviewCommentParent(review thread.Review, comment thread.ReviewComment) string {
	if comment.ReplyTo != 0 && c.reviewComments[comment.ReplyTo] {
		return c.List.objectID(c.thread.Number, reviewCommentPrefix, comment.ReplyTo)
	}
	if patchID, ok := c.patchByPath[comment.Path]; ok {
		return patchID
	}
	if reviewID, ok := c.reviewMessages[review.ID]; ok {
		return reviewID
	}
	return c.root
}

// events is one message per merge, close and reopen.
func (c *conversion) events() []Message {
	// GitHub records a close with every merge. The merge says it all.
	var mergedAt time.Time
	for _, event := range c.thread.Events {
		if event.Kind == thread.EventMerged {
			mergedAt = event.At
		}
	}

	var messages []Message
	for _, event := range c.thread.Events {
		redundant := event.Kind == thread.EventClosed && !mergedAt.IsZero() && !event.At.Before(mergedAt)
		if redundant {
			continue
		}
		id := c.List.EventID(c.thread.Number, string(event.Kind), event.At)
		message := c.reply(id, c.root, event.Actor, event.At)
		message.URL = c.thread.URL()
		message.Body = c.eventBody(event)
		messages = append(messages, message)
	}
	return messages
}

// eventBody is the one line a merge, close or reopen says.
func (c *conversion) eventBody(event thread.Event) string {
	switch event.Kind {
	case thread.EventMerged:
		return fmt.Sprintf(mergedBody, event.Ref, event.CommitOID)
	case thread.EventReopened:
		return reopenedBody
	}

	// What is left is a close, which reads differently for a pull
	// request and for each reason an issue can close for.
	if c.thread.Kind == thread.KindPullRequest {
		return closedPullBody
	}
	switch event.Reason {
	case thread.CloseNotPlanned:
		return closedNotPlannedBody
	case thread.CloseDuplicate:
		return closedDuplicateBody
	default:
		return closedIssueBody
	}
}

// normalize turns text from GitHub into a mail body: Unix line ends, HTML
// tidied into Markdown, no trailing blank lines, and one final newline.
// Empty text stays empty.
func normalize(text string) string {
	unix := strings.ReplaceAll(text, "\r\n", "\n")
	unix = strings.ReplaceAll(unix, "\r", "\n")
	trimmed := strings.TrimRight(tidy(unix), " \t\n")
	if trimmed == "" {
		return ""
	}
	return trimmed + "\n"
}

// quoteHunk quotes the end of a diff hunk under a line that names the file.
func quoteHunk(path, hunk string) string {
	var quoted strings.Builder
	quoted.WriteString(quotePrefix + "diff --git a/" + path + " b/" + path + "\n")

	// A comment GitHub no longer has a hunk for quotes only the file.
	lines := strings.Split(strings.TrimRight(normalize(hunk), "\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return quoted.String()
	}

	// The first line is the hunk header, which is always kept. Of the
	// rest, only the last lines are.
	header, rest := lines[0], lines[1:]
	quoted.WriteString(quotePrefix + header + "\n")
	if len(rest) > quotedHunkLines {
		quoted.WriteString(quotePrefix + hunkCutMark + "\n")
		rest = rest[len(rest)-quotedHunkLines:]
	}
	for _, line := range rest {
		quoted.WriteString(quotePrefix + line + "\n")
	}
	return quoted.String()
}
