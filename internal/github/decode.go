package github

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/fzakaria/nixlore/internal/thread"
)

// The values of __typename the decoder tells apart.
const (
	typeIssue         = "Issue"
	typePullRequest   = "PullRequest"
	typeMergedEvent   = "MergedEvent"
	typeClosedEvent   = "ClosedEvent"
	typeReopenedEvent = "ReopenedEvent"
)

// The names Thread.Truncated uses for the connections of a thread.
const (
	connectionCommits        = thread.TruncatedCommits
	connectionComments       = "comments"
	connectionReviews        = "reviews"
	connectionReviewComments = "review comments"
	connectionTimeline       = "timeline"
)

// actor is an account in GitHub's answer. GitHub answers null for an
// account that was deleted, which decodes as the zero actor.
type actor struct {
	Login string `json:"login"`
}

// pageInfo is the paging state of a connection.
type pageInfo struct {
	HasNextPage bool   `json:"hasNextPage"`
	EndCursor   string `json:"endCursor"`
}

// commentNode is a comment on the thread.
type commentNode struct {
	DatabaseID int64     `json:"databaseId"`
	Author     actor     `json:"author"`
	Body       string    `json:"body"`
	BodyHTML   string    `json:"bodyHTML"`
	CreatedAt  time.Time `json:"createdAt"`
}

// reviewCommentNode is a comment on the diff.
type reviewCommentNode struct {
	DatabaseID int64     `json:"databaseId"`
	Author     actor     `json:"author"`
	Body       string    `json:"body"`
	BodyHTML   string    `json:"bodyHTML"`
	CreatedAt  time.Time `json:"createdAt"`
	Path       string    `json:"path"`
	DiffHunk   string    `json:"diffHunk"`
	ReplyTo    struct {
		DatabaseID int64 `json:"databaseId"`
	} `json:"replyTo"`
}

// reviewNode is a review with its comments on the diff.
type reviewNode struct {
	DatabaseID  int64     `json:"databaseId"`
	Author      actor     `json:"author"`
	State       string    `json:"state"`
	Body        string    `json:"body"`
	BodyHTML    string    `json:"bodyHTML"`
	SubmittedAt time.Time `json:"submittedAt"`
	Comments    struct {
		PageInfo pageInfo            `json:"pageInfo"`
		Nodes    []reviewCommentNode `json:"nodes"`
	} `json:"comments"`
}

// commitNode is a commit of a pull request.
type commitNode struct {
	Commit struct {
		OID             string    `json:"oid"`
		MessageHeadline string    `json:"messageHeadline"`
		AuthoredDate    time.Time `json:"authoredDate"`
		Author          struct {
			Name  string `json:"name"`
			Email string `json:"email"`
			User  actor  `json:"user"`
		} `json:"author"`
	} `json:"commit"`
}

// eventNode is a merge, close or reopen in the timeline.
type eventNode struct {
	Typename     string    `json:"__typename"`
	Actor        actor     `json:"actor"`
	CreatedAt    time.Time `json:"createdAt"`
	MergeRefName string    `json:"mergeRefName"`
	StateReason  string    `json:"stateReason"`
	Commit       struct {
		OID string `json:"oid"`
	} `json:"commit"`
}

// threadNode is the issue or pull request GitHub answers threadQuery with.
type threadNode struct {
	Typename    string    `json:"__typename"`
	ID          string    `json:"id"`
	Number      int       `json:"number"`
	Title       string    `json:"title"`
	Body        string    `json:"body"`
	BodyHTML    string    `json:"bodyHTML"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
	State       string    `json:"state"`
	IsDraft     bool      `json:"isDraft"`
	Author      actor     `json:"author"`
	BaseRefName string    `json:"baseRefName"`
	BaseRefOID  string    `json:"baseRefOid"`
	Additions   int       `json:"additions"`
	Deletions   int       `json:"deletions"`
	Changed     int       `json:"changedFiles"`
	Labels      struct {
		Nodes []struct {
			Name  string `json:"name"`
			Color string `json:"color"`
		} `json:"nodes"`
	} `json:"labels"`
	Commits struct {
		PageInfo pageInfo     `json:"pageInfo"`
		Nodes    []commitNode `json:"nodes"`
	} `json:"commits"`
	Comments struct {
		PageInfo pageInfo      `json:"pageInfo"`
		Nodes    []commentNode `json:"nodes"`
	} `json:"comments"`
	Reviews struct {
		PageInfo pageInfo     `json:"pageInfo"`
		Nodes    []reviewNode `json:"nodes"`
	} `json:"reviews"`
	TimelineItems struct {
		PageInfo pageInfo    `json:"pageInfo"`
		Nodes    []eventNode `json:"nodes"`
	} `json:"timelineItems"`
}

// Decode turns the node GitHub answered for one issue or pull request of
// owner/repo into a thread.
func Decode(owner, repo string, raw []byte) (*thread.Thread, error) {
	var node threadNode
	if err := json.Unmarshal(raw, &node); err != nil {
		return nil, fmt.Errorf("decode thread: %w", err)
	}

	// The thread itself.
	decoded := &thread.Thread{
		Owner:     owner,
		Repo:      repo,
		Number:    node.Number,
		Title:     node.Title,
		Body:      node.Body,
		Author:    node.Author.Login,
		CreatedAt: node.CreatedAt,
		UpdatedAt: node.UpdatedAt,
		BodyHTML:  node.BodyHTML,
		State:     thread.State(node.State),
		Draft:     node.IsDraft,
		BaseRef:   node.BaseRefName,
		BaseOID:   node.BaseRefOID,

		Additions:    node.Additions,
		Deletions:    node.Deletions,
		ChangedFiles: node.Changed,
	}
	for _, label := range node.Labels.Nodes {
		decoded.Labels = append(decoded.Labels, thread.Label{Name: label.Name, Color: label.Color})
	}
	switch node.Typename {
	case typeIssue:
		decoded.Kind = thread.KindIssue
	case typePullRequest:
		decoded.Kind = thread.KindPullRequest
	default:
		return nil, fmt.Errorf("decode thread: #%d is a %q, not an issue or a pull request", node.Number, node.Typename)
	}

	// The commits, for a pull request.
	for _, entry := range node.Commits.Nodes {
		commit := entry.Commit
		decoded.Commits = append(decoded.Commits, thread.Commit{
			OID:         commit.OID,
			Headline:    commit.MessageHeadline,
			AuthorLogin: commit.Author.User.Login,
			AuthorName:  commit.Author.Name,
			AuthorEmail: commit.Author.Email,
			AuthoredAt:  commit.AuthoredDate,
		})
	}

	// The comments on the thread.
	for _, comment := range node.Comments.Nodes {
		decoded.Comments = append(decoded.Comments, thread.Comment{
			ID:        comment.DatabaseID,
			Author:    comment.Author.Login,
			Body:      comment.Body,
			BodyHTML:  comment.BodyHTML,
			CreatedAt: comment.CreatedAt,
		})
	}

	// The reviews and their comments on the diff.
	reviewCommentsCut := false
	for _, review := range node.Reviews.Nodes {
		converted := thread.Review{
			ID:          review.DatabaseID,
			Author:      review.Author.Login,
			State:       thread.ReviewState(review.State),
			Body:        review.Body,
			BodyHTML:    review.BodyHTML,
			SubmittedAt: review.SubmittedAt,
		}
		for _, comment := range review.Comments.Nodes {
			converted.Comments = append(converted.Comments, thread.ReviewComment{
				ID:        comment.DatabaseID,
				Author:    comment.Author.Login,
				Body:      comment.Body,
				BodyHTML:  comment.BodyHTML,
				CreatedAt: comment.CreatedAt,
				Path:      comment.Path,
				DiffHunk:  comment.DiffHunk,
				ReplyTo:   comment.ReplyTo.DatabaseID,
			})
		}
		reviewCommentsCut = reviewCommentsCut || review.Comments.PageInfo.HasNextPage
		decoded.Reviews = append(decoded.Reviews, converted)
	}

	// The merges, closes and reopens.
	for _, event := range node.TimelineItems.Nodes {
		converted := thread.Event{Actor: event.Actor.Login, At: event.CreatedAt}
		switch event.Typename {
		case typeMergedEvent:
			converted.Kind = thread.EventMerged
			converted.Ref = event.MergeRefName
			converted.CommitOID = event.Commit.OID
		case typeClosedEvent:
			converted.Kind = thread.EventClosed
			converted.Reason = thread.CloseReason(event.StateReason)
		case typeReopenedEvent:
			converted.Kind = thread.EventReopened
		default:
			continue
		}
		decoded.Events = append(decoded.Events, converted)
	}

	// Every connection that GitHub cut at one page is named.
	cuts := []struct {
		name string
		cut  bool
	}{
		{connectionCommits, node.Commits.PageInfo.HasNextPage},
		{connectionComments, node.Comments.PageInfo.HasNextPage},
		{connectionReviews, node.Reviews.PageInfo.HasNextPage},
		{connectionReviewComments, reviewCommentsCut},
		{connectionTimeline, node.TimelineItems.PageInfo.HasNextPage},
	}
	for _, connection := range cuts {
		if connection.cut {
			decoded.Truncated = append(decoded.Truncated, connection.name)
		}
	}
	return decoded, nil
}
