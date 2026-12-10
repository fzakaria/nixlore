package web

import (
	"context"
	"errors"
	"html/template"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/fzakaria/nixlore/internal/github"
	"github.com/fzakaria/nixlore/internal/mail"
	"github.com/fzakaria/nixlore/internal/spool"
	"github.com/fzakaria/nixlore/internal/thread"
)

const (
	// openPatchLimit and openLineLimit decide whether the patches of a
	// pull request are shown open: a series this short, whose patches
	// are each this small, is read faster than it is unfolded.
	openPatchLimit = 3
	openLineLimit  = 400

	// noticeNotArchived is shown for a commit whose message public-inbox
	// does not hold.
	noticeNotArchived = "The patch of this commit is not in the archive yet."

	// htmlMediaType is what a browser names in its Accept header when
	// the browser asks for a page.
	htmlMediaType = "text/html"

	// The suffixes public-inbox serves a message under.
	rawSuffix  = "raw"
	mboxSuffix = "t.mbox.gz"
	atomSuffix = "t.atom"

	// The kinds of entry in the discussion of a thread, which are also
	// CSS classes.
	itemComment = "comment"
	itemReview  = "review"
	itemEvent   = "event"

	// What a review's verdict is called on the page.
	verdictApproved         = "approved"
	verdictChangesRequested = "requested changes"

	// The CSS classes of the two verdicts.
	classApproved         = "approved"
	classChangesRequested = "changes"

	// The fragments GitHub uses to link to one part of a thread.
	commentFragment       = "#issuecomment-"
	reviewFragment        = "#pullrequestreview-"
	reviewCommentFragment = "#discussion_r"
)

// patchView is one commit of a pull request on the thread's page.
type patchView struct {
	Anchor  string
	Index   int
	Total   int
	Subject string
	Author  string
	OID     string

	// CommitURL is the commit on GitHub. RawURL is the patch mail.
	CommitURL string
	RawURL    string

	// Parsed is the patch. Notice says why there is none.
	Parsed parsedPatch
	Notice string

	// Open says whether the patch is shown unfolded.
	Open bool

	// Truncated says the hunks were too large to carry.
	Truncated bool
}

// inlineView is one comment on the diff.
type inlineView struct {
	Anchor    string
	Login     string
	At        time.Time
	GitHubURL string
	RawURL    string
	Path      string
	Hunk      []diffLine
	HTML      template.HTML
	Text      string

	// ReplyTo is the anchor of the comment this one answers. A reply
	// does not repeat the hunk.
	ReplyTo string
}

// itemView is one entry of the discussion: a comment, a review with its
// comments on the diff, or a change of state.
type itemView struct {
	Anchor    string
	Kind      string
	Login     string
	At        time.Time
	GitHubURL string
	RawURL    string

	// Verdict is set for a review that approved or asked for changes,
	// and VerdictClass is the CSS class it is drawn with.
	Verdict      string
	VerdictClass string

	// HTML is GitHub's rendering of the body. Text is the body itself,
	// shown when the spool has no rendering.
	HTML template.HTML
	Text string

	Inline []inlineView

	// Event is what happened, for a change of state, with the commit of
	// a merge.
	Event     string
	CommitOID string
	CommitURL string
}

// commitsSuffix follows the address of a pull request on GitHub to list
// its commits.
const commitsSuffix = "/commits"

// threadPage is the data of a thread's page.
type threadPage struct {
	site
	Thread    *thread.Thread
	Kind      string
	State     stateView
	GitHubURL string

	// Maintainer is the pull request on maintainermode.org, which knows
	// the packages it touches and where it stands in the review queues.
	Maintainer string

	// The thread as mail, at public-inbox.
	MessageID string
	MboxURL   string
	AtomURL   string
	RawURL    string
	LoreURL   string

	HTML    template.HTML
	Text    string
	Patches []patchView
	Items   []itemView

	// MorePatches says that the pull request has more commits than the
	// archive holds, and CommitsURL is where GitHub lists them all.
	MorePatches bool
	CommitsURL  string

	// Cut names what else of the thread the archive holds only the
	// first part of, such as "reviews".
	Cut []string
}

// notFoundPage is the data of the page for a thread the spool lacks.
type notFoundPage struct {
	site
	Number    int
	GitHubURL string
}

// threadOrProxy serves the page of a thread when the path names a number,
// and leaves every other name under the list to public-inbox.
func (s *Server) threadOrProxy(writer http.ResponseWriter, request *http.Request) {
	number, err := strconv.Atoi(request.PathValue("id"))
	if err != nil || number <= 0 {
		s.proxy.ServeHTTP(writer, request)
		return
	}

	// A thread the spool does not hold may still exist on GitHub.
	raw, err := s.Spool.Get(number)
	if errors.Is(err, spool.ErrAbsent) {
		missing := &thread.Thread{Owner: s.Owner, Repo: s.Repo, Number: number, Kind: thread.KindIssue}
		s.render(writer, http.StatusNotFound, pageNotFound, notFoundPage{site: s.site(""), Number: number, GitHubURL: missing.URL()})
		return
	}
	if err != nil {
		http.Error(writer, err.Error(), http.StatusInternalServerError)
		return
	}
	decoded, err := github.Decode(s.Owner, s.Repo, raw)
	if err != nil {
		http.Error(writer, err.Error(), http.StatusInternalServerError)
		return
	}
	s.render(writer, http.StatusOK, pageThread, s.threadPage(request.Context(), decoded))
}

// messageOrProxy handles an address under a Message-ID. For a browser,
// the page of a message, and the two thread views public-inbox has for
// the message, lead to the message on the thread's page. Every other form
// is public-inbox's, and so is every request a program makes: b4 asks for
// the page of a message to learn where the thread's mbox is.
func (s *Server) messageOrProxy(writer http.ResponseWriter, request *http.Request) {
	id := "<" + request.PathValue("id") + ">"
	ref, ours := s.List.ParseID(id)
	isPage := false
	switch request.PathValue("rest") {
	case "", "T/", "t/":
		isPage = true
	}
	if !ours || !isPage || !wantsPage(request) {
		s.proxy.ServeHTTP(writer, request)
		return
	}

	target := s.threadPath(ref.Number)
	if fragment := anchor(id); fragment != "" {
		target += "#" + fragment
	}
	http.Redirect(writer, request, target, http.StatusFound)
}

// wantsPage says whether a request comes from a browser that asks for a
// page: a GET that names HTML among what the browser accepts. Mail tools
// and curl accept anything and name nothing.
func wantsPage(request *http.Request) bool {
	if request.Method != http.MethodGet {
		return false
	}
	return strings.Contains(request.Header.Get("Accept"), htmlMediaType)
}

// threadPage builds the page of a thread.
func (s *Server) threadPage(ctx context.Context, t *thread.Thread) threadPage {
	root := s.List.ThreadID(t.Number)
	page := threadPage{
		site:      s.site(""),
		Thread:    t,
		Kind:      kindLabel(t.Kind),
		State:     stateOf(t.State, t.Draft),
		GitHubURL: t.URL(),
		MessageID: unbracket(root),
		MboxURL:   s.messagePath(root, mboxSuffix),
		AtomURL:   s.messagePath(root, atomSuffix),
		RawURL:    s.messagePath(root, rawSuffix),
		LoreURL:   lorePrefix + s.messagePath(root, "T/"),
		HTML:      template.HTML(t.BodyHTML),
	}
	if t.BodyHTML == "" {
		page.Text = t.Body
	}
	if t.Kind == thread.KindPullRequest {
		page.Maintainer = "https://maintainermode.org/pr/" + strconv.Itoa(t.Number)
	}

	page.Patches = s.patches(ctx, t)

	// What GitHub cut short. The commits are said where the patches
	// are, and the rest in one note.
	for _, name := range t.Truncated {
		if name == thread.TruncatedCommits {
			page.MorePatches = true
			page.CommitsURL = page.GitHubURL + commitsSuffix
			continue
		}
		page.Cut = append(page.Cut, name)
	}
	page.Items = append(page.Items, s.comments(t)...)
	page.Items = append(page.Items, s.reviews(t)...)
	page.Items = append(page.Items, s.events(t)...)

	// The discussion reads in the order it happened. A stable sort keeps
	// entries of the same instant in the order above.
	sort.SliceStable(page.Items, func(i, j int) bool {
		return page.Items[i].At.Before(page.Items[j].At)
	})
	return page
}

// patches builds the commits of a pull request. The patches come from the
// messages public-inbox holds for the thread.
func (s *Server) patches(ctx context.Context, t *thread.Thread) []patchView {
	total := len(t.Commits)
	if total == 0 {
		return nil
	}

	// A thread public-inbox cannot give is a thread the spool has and
	// the archive does not yet, and every commit then says so.
	messages, err := s.archivedThread(ctx, t.Number)
	if err != nil {
		messages = nil
	}

	views := make([]patchView, 0, total)
	for position, commit := range t.Commits {
		id := s.List.PatchID(t.Number, commit.OID)
		view := patchView{
			Anchor:    anchor(id),
			Index:     position + 1,
			Total:     total,
			Subject:   commit.Headline,
			Author:    commit.AuthorName,
			OID:       commit.OID,
			CommitURL: t.URL() + "/commits/" + commit.OID,
			RawURL:    s.messagePath(id, rawSuffix),
		}

		// A commit without a patch keeps its place, with the reason.
		message, found := messages[id]
		if !found {
			view.Notice = noticeNotArchived
			views = append(views, view)
			continue
		}
		if reason, isPlaceholder := mail.Placeholder(message.Body); isPlaceholder {
			view.Notice = reason
			views = append(views, view)
			continue
		}

		// The message speaks for the commit: its subject and its author.
		view.Parsed = parsePatch(message.Body)
		view.Truncated = mail.LostHunks(message.Body)
		view.Subject = strings.TrimPrefix(message.Subject, mail.SeriesPrefix(view.Index, total)+" ")
		if message.Author != "" {
			view.Author = message.Author
		}
		views = append(views, view)
	}

	// A short series of small patches is shown open.
	open := total <= openPatchLimit
	for _, view := range views {
		open = open && view.Parsed.Size() <= openLineLimit
	}
	for index := range views {
		views[index].Open = open
	}
	return views
}

// body picks what to show for a body: GitHub's rendering, or the source
// when the spool has none.
func body(html, source string) (template.HTML, string) {
	if html != "" {
		return template.HTML(html), ""
	}
	return "", source
}

// comments builds the comments on the thread.
func (s *Server) comments(t *thread.Thread) []itemView {
	views := make([]itemView, 0, len(t.Comments))
	for _, comment := range t.Comments {
		id := s.List.CommentID(t.Number, comment.ID)
		view := itemView{
			Anchor:    anchor(id),
			Kind:      itemComment,
			Login:     login(comment.Author),
			At:        comment.CreatedAt,
			GitHubURL: t.URL() + commentFragment + strconv.FormatInt(comment.ID, 10),
			RawURL:    s.messagePath(id, rawSuffix),
		}
		view.HTML, view.Text = body(comment.BodyHTML, comment.Body)
		views = append(views, view)
	}
	return views
}

// reviews builds the reviews, each with its comments on the diff. A
// review that has no verdict, no summary and no comments is not shown.
func (s *Server) reviews(t *thread.Thread) []itemView {
	var views []itemView
	for _, review := range t.Reviews {
		id := s.List.ReviewID(t.Number, review.ID)
		view := itemView{
			Anchor:    anchor(id),
			Kind:      itemReview,
			Login:     login(review.Author),
			At:        review.SubmittedAt,
			GitHubURL: t.URL() + reviewFragment + strconv.FormatInt(review.ID, 10),
		}
		switch review.State {
		case thread.ReviewApproved:
			view.Verdict, view.VerdictClass = verdictApproved, classApproved
		case thread.ReviewChangesRequested:
			view.Verdict, view.VerdictClass = verdictChangesRequested, classChangesRequested
		}
		view.HTML, view.Text = body(review.BodyHTML, review.Body)

		// Only a review with a verdict or a summary is a message of its
		// own at public-inbox.
		hasMessage := view.Verdict != "" || review.Body != ""
		if hasMessage {
			view.RawURL = s.messagePath(id, rawSuffix)
		}

		for _, comment := range review.Comments {
			commentID := s.List.ReviewCommentID(t.Number, comment.ID)
			inline := inlineView{
				Anchor:    anchor(commentID),
				Login:     login(comment.Author),
				At:        comment.CreatedAt,
				GitHubURL: t.URL() + reviewCommentFragment + strconv.FormatInt(comment.ID, 10),
				RawURL:    s.messagePath(commentID, rawSuffix),
				Path:      comment.Path,
			}
			inline.HTML, inline.Text = body(comment.BodyHTML, comment.Body)
			if comment.ReplyTo != 0 {
				inline.ReplyTo = anchor(s.List.ReviewCommentID(t.Number, comment.ReplyTo))
			} else {
				inline.Hunk = hunkLines(comment.DiffHunk)
			}
			view.Inline = append(view.Inline, inline)
		}

		if !hasMessage && len(view.Inline) == 0 {
			continue
		}
		views = append(views, view)
	}
	return views
}

// events builds the merges, closes and reopens.
func (s *Server) events(t *thread.Thread) []itemView {
	// GitHub records a close with every merge. The merge says it all.
	var mergedAt time.Time
	for _, event := range t.Events {
		if event.Kind == thread.EventMerged {
			mergedAt = event.At
		}
	}

	var views []itemView
	for _, event := range t.Events {
		redundant := event.Kind == thread.EventClosed && !mergedAt.IsZero() && !event.At.Before(mergedAt)
		if redundant {
			continue
		}
		id := s.List.EventID(t.Number, string(event.Kind), event.At)
		view := itemView{
			Anchor:    anchor(id),
			Kind:      itemEvent,
			Login:     login(event.Actor),
			At:        event.At,
			GitHubURL: t.URL(),
			RawURL:    s.messagePath(id, rawSuffix),
		}
		switch event.Kind {
		case thread.EventMerged:
			view.Event = "merged into " + event.Ref + " as"
			view.CommitOID = event.CommitOID
			view.CommitURL = "https://github.com/" + t.Owner + "/" + t.Repo + "/commit/" + event.CommitOID
		case thread.EventReopened:
			view.Event = "reopened this"
		default:
			view.Event = closeText(t.Kind, event.Reason)
		}
		views = append(views, view)
	}
	return views
}

// closeText is what a close says, by kind of thread and reason.
func closeText(kind thread.Kind, reason thread.CloseReason) string {
	if kind == thread.KindPullRequest {
		return "closed this without merging"
	}
	switch reason {
	case thread.CloseNotPlanned:
		return "closed this as not planned"
	case thread.CloseDuplicate:
		return "closed this as a duplicate"
	default:
		return "closed this"
	}
}
