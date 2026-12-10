// Package thread is the model of one GitHub issue or pull request and its
// discussion. The model is independent of how GitHub's API spells the data:
// internal/github decodes into it and internal/mail converts out of it.
package thread

import (
	"strconv"
	"time"
)

// Kind says whether a thread is an issue or a pull request. GitHub numbers
// both from one sequence, so a number alone does not tell.
type Kind string

// The value of each kind is the path segment GitHub uses in the URL of
// such a thread.
const (
	KindIssue       Kind = "issues"
	KindPullRequest Kind = "pull"
)

// ReviewState is the verdict of one pull request review, spelled as
// GitHub's GraphQL API spells it.
type ReviewState string

const (
	ReviewApproved         ReviewState = "APPROVED"
	ReviewChangesRequested ReviewState = "CHANGES_REQUESTED"
	ReviewCommented        ReviewState = "COMMENTED"
	ReviewDismissed        ReviewState = "DISMISSED"
	ReviewPending          ReviewState = "PENDING"
)

// EventKind is a change of state of the thread that becomes a message of
// its own, the way a kernel maintainer replies "applied, thanks".
type EventKind string

const (
	EventMerged   EventKind = "merged"
	EventClosed   EventKind = "closed"
	EventReopened EventKind = "reopened"
)

// CloseReason is why an issue was closed, spelled as GitHub spells it.
type CloseReason string

const (
	CloseCompleted  CloseReason = "COMPLETED"
	CloseNotPlanned CloseReason = "NOT_PLANNED"
	CloseDuplicate  CloseReason = "DUPLICATE"
)

// State is where a thread stands, spelled as GitHub spells it. Only a pull
// request can be merged.
type State string

const (
	StateOpen   State = "OPEN"
	StateClosed State = "CLOSED"
	StateMerged State = "MERGED"
)

// Label is a label of a thread: its name and the color GitHub shows it
// in, as six hex digits.
type Label struct {
	Name  string
	Color string
}

// GhostLogin is the login GitHub shows for an account that was deleted.
// The API returns no author for such an account.
const GhostLogin = "ghost"

// TruncatedCommits is the name Thread.Truncated holds for a pull request
// with more commits than the fetcher took.
const TruncatedCommits = "commits"

// Thread is one issue or pull request with everything said in it.
type Thread struct {
	Owner     string
	Repo      string
	Number    int
	Kind      Kind
	Title     string
	Body      string
	Author    string
	CreatedAt time.Time
	UpdatedAt time.Time

	// BodyHTML is GitHub's rendering of Body. The mail carries Body, the
	// source the author typed. The web pages show BodyHTML.
	BodyHTML string

	// State, Draft and Labels are as of the fetch. A message never
	// carries them, because a message cannot change after it is sent.
	State  State
	Draft  bool
	Labels []Label

	// Additions, Deletions and ChangedFiles are the size of a pull
	// request's diff.
	Additions    int
	Deletions    int
	ChangedFiles int

	// BaseRef and BaseOID name the branch a pull request targets and the
	// commit that branch pointed at. Both are empty for an issue.
	BaseRef string
	BaseOID string

	// Commits are the commits of a pull request's head, oldest first.
	Commits  []Commit
	Comments []Comment
	Reviews  []Review
	Events   []Event

	// Truncated names the connections GitHub cut at one page, such as
	// "reviews". The fetcher follows only the comments of the thread
	// past the first page.
	Truncated []string
}

// URL is the address of the thread on GitHub.
func (t *Thread) URL() string {
	return "https://github.com/" + t.Owner + "/" + t.Repo + "/" + string(t.Kind) + "/" + strconv.Itoa(t.Number)
}

// Commit is one commit of a pull request. The patch of the commit comes
// from git, not from the API.
type Commit struct {
	OID      string
	Headline string

	// AuthorLogin is the GitHub account of the commit's author, when
	// GitHub ties the author's address to one. AuthorName and
	// AuthorEmail are what the commit itself records.
	AuthorLogin string
	AuthorName  string
	AuthorEmail string
	AuthoredAt  time.Time
}

// Comment is a comment on the thread as a whole.
type Comment struct {
	ID        int64
	Author    string
	Body      string
	BodyHTML  string
	CreatedAt time.Time
}

// Review is one submitted review of a pull request: a verdict, an optional
// summary, and the comments the reviewer left on lines of the diff.
type Review struct {
	ID          int64
	Author      string
	State       ReviewState
	Body        string
	BodyHTML    string
	SubmittedAt time.Time
	Comments    []ReviewComment
}

// ReviewComment is a comment on a line of the diff.
type ReviewComment struct {
	ID        int64
	Author    string
	Body      string
	BodyHTML  string
	CreatedAt time.Time

	// Path and DiffHunk say where in the diff the comment sits.
	Path     string
	DiffHunk string

	// ReplyTo is the ID of the review comment this one answers, or zero
	// when the comment starts a conversation.
	ReplyTo int64
}

// Event is a merge, a close or a reopen.
type Event struct {
	Kind  EventKind
	Actor string
	At    time.Time

	// CommitOID and Ref are set for a merge: the merge commit and the
	// branch it landed on.
	CommitOID string
	Ref       string

	// Reason is set for the close of an issue.
	Reason CloseReason
}
