// Package github reads issues and pull requests from GitHub's GraphQL API
// and decodes them into threads.
package github

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ErrNotFound says GitHub has no issue or pull request with the number.
// Numbers are also spent on discussions and on threads that were deleted.
var ErrNotFound = errors.New("no issue or pull request with that number")

const (
	// DefaultEndpoint is GitHub's GraphQL API.
	DefaultEndpoint = "https://api.github.com/graphql"

	// userAgent names the client to GitHub, which rejects a request
	// without one.
	userAgent = "nixlore"

	// maxAttempts is how often one request is tried before its failure
	// is returned.
	maxAttempts = 4

	// retryDelay is the wait before the second attempt. Each further
	// attempt waits twice as long as the one before.
	retryDelay = 2 * time.Second

	// DefaultReserve is the number of points of GitHub's hourly budget
	// a client leaves unspent. At or below the reserve it waits for the
	// budget to reset, so the token stays usable for its owner.
	DefaultReserve = 100

	// errorBodyLimit is how much of an error response is quoted.
	errorBodyLimit = 200

	// The types of GraphQL error the client acts on.
	errorTypeNotFound    = "NOT_FOUND"
	errorTypeRateLimited = "RATE_LIMITED"

	// internalErrorPrefix starts the message of the GraphQL error GitHub
	// answers with when the fault is its own. The error has no type and
	// comes with status 200, and the same request succeeds a moment
	// later.
	internalErrorPrefix = "Something went wrong while executing your query"

	// retryAfterHeader is how GitHub says how long to back off.
	retryAfterHeader = "Retry-After"

	// commentsKey is the field of a thread node that holds its comments.
	commentsKey = "comments"
)

// Client talks to GitHub's GraphQL API.
type Client struct {
	// Endpoint is the URL of the API. Empty means DefaultEndpoint.
	Endpoint string

	// Token is a GitHub token. Reading a public repository needs no scope.
	Token string

	// HTTP is the client requests go through. Nil means the default.
	HTTP *http.Client

	// Reserve is the number of points of the hourly budget the client
	// leaves unspent. Zero means DefaultReserve. A long backfill keeps
	// a larger reserve, so the sync that shares its token always has
	// points to spend.
	Reserve int

	// Logf, when set, is told what a watcher of a long run wants to
	// know: that an attempt failed and is tried again, and that the
	// client stopped to wait for the hourly budget.
	Logf func(format string, arguments ...any)

	// sleep waits, or returns early when the context ends. Tests replace
	// sleep so that a retry takes no time.
	sleep func(context.Context, time.Duration) error
}

// rateLimit is what GitHub says is left of the hourly budget.
type rateLimit struct {
	Remaining int       `json:"remaining"`
	ResetAt   time.Time `json:"resetAt"`
}

// graphQLError is one entry of the errors GitHub answers with.
type graphQLError struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

// envelope is the outer shape of every GraphQL answer.
type envelope struct {
	Data   json.RawMessage `json:"data"`
	Errors []graphQLError  `json:"errors"`
}

// temporaryError marks a failure worth another attempt, and how long to
// wait before making it.
type temporaryError struct {
	cause error
	wait  time.Duration

	// status is the HTTP status GitHub answered with, or zero when the
	// failure came without an answer.
	status int
}

// rendering says whether a thread is asked for with the HTML GitHub
// renders of every body, or with the Markdown alone.
type rendering int

const (
	withHTML rendering = iota
	markdownOnly
)

// serverFailure reports whether a request failed, after all its attempts,
// because GitHub answered with a failure of its own.
func serverFailure(err error) bool {
	var temporary *temporaryError
	return errors.As(err, &temporary) && temporary.status >= http.StatusInternalServerError
}

func (e *temporaryError) Error() string { return e.cause.Error() }
func (e *temporaryError) Unwrap() error { return e.cause }

// logf passes a line to Logf, when there is one.
func (c *Client) logf(format string, arguments ...any) {
	if c.Logf != nil {
		c.Logf(format, arguments...)
	}
}

// wait sleeps for the duration, or until the context ends.
func (c *Client) wait(ctx context.Context, duration time.Duration) error {
	if c.sleep != nil {
		return c.sleep(ctx, duration)
	}
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// query sends one GraphQL request, retrying a temporary failure, and
// decodes the data of the answer into result.
func (c *Client) query(ctx context.Context, query string, variables map[string]any, result any) error {
	delay := retryDelay
	var last error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		err := c.attempt(ctx, query, variables, result)
		if err == nil {
			return nil
		}

		// Only a temporary failure is tried again.
		var temporary *temporaryError
		if !errors.As(err, &temporary) {
			return err
		}
		last = err
		if attempt == maxAttempts {
			break
		}

		// GitHub's own figure for the wait wins over the backoff.
		pause := delay
		if temporary.wait > 0 {
			pause = temporary.wait
		}
		c.logf("github: attempt %d of %d failed, trying again in %s: %v", attempt, maxAttempts, pause, err)
		if err := c.wait(ctx, pause); err != nil {
			return err
		}
		delay *= 2
	}
	return fmt.Errorf("gave up after %d attempts: %w", maxAttempts, last)
}

// attempt sends the request once.
func (c *Client) attempt(ctx context.Context, query string, variables map[string]any, result any) error {
	// Build the request.
	payload, err := json.Marshal(map[string]any{"query": query, "variables": variables})
	if err != nil {
		return err
	}
	endpoint := c.Endpoint
	if endpoint == "" {
		endpoint = DefaultEndpoint
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+c.Token)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("User-Agent", userAgent)

	// Send the request. A failure of the connection is temporary.
	client := c.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	response, err := client.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &temporaryError{cause: err}
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return &temporaryError{cause: err}
	}

	// A status other than 200 is temporary when GitHub is overloaded or
	// asks the client to slow down, and final otherwise.
	if response.StatusCode != http.StatusOK {
		failure := fmt.Errorf("github answered %s: %s", response.Status, snippet(body))
		if !isTemporaryStatus(response.StatusCode) {
			return failure
		}
		seconds, _ := strconv.Atoi(response.Header.Get(retryAfterHeader))
		return &temporaryError{cause: failure, wait: time.Duration(seconds) * time.Second, status: response.StatusCode}
	}

	// A GraphQL error comes with status 200.
	var answer envelope
	if err := json.Unmarshal(body, &answer); err != nil {
		return fmt.Errorf("decode answer: %w: %s", err, snippet(body))
	}
	if err := classify(answer.Errors); err != nil {
		return err
	}
	if err := json.Unmarshal(answer.Data, result); err != nil {
		return fmt.Errorf("decode answer: %w", err)
	}

	// With the budget nearly spent, the next request waits for the reset.
	var budget struct {
		RateLimit *rateLimit `json:"rateLimit"`
	}
	if err := json.Unmarshal(answer.Data, &budget); err != nil || budget.RateLimit == nil {
		return nil
	}
	reserve := c.Reserve
	if reserve == 0 {
		reserve = DefaultReserve
	}
	if budget.RateLimit.Remaining > reserve {
		return nil
	}

	// The budget is down to the reserve. The wait can take most of an
	// hour, so the log says that the client is waiting and until when.
	reset := budget.RateLimit.ResetAt
	c.logf("github: %d points left of the hourly budget, at the reserve of %d: waiting %s for the reset at %s",
		budget.RateLimit.Remaining, reserve, max(0, time.Until(reset)).Round(time.Second), reset.UTC().Format(time.RFC3339))
	if err := c.wait(ctx, time.Until(reset)); err != nil {
		return err
	}
	c.logf("github: the hourly budget was reset, going on")
	return nil
}

// isTemporaryStatus says whether an HTTP status is worth another attempt:
// GitHub's rate limits, and the failures of its own servers.
func isTemporaryStatus(status int) bool {
	switch status {
	case http.StatusForbidden, http.StatusTooManyRequests:
		return true
	}
	return status >= http.StatusInternalServerError
}

// classify turns the errors of a GraphQL answer into one error.
func classify(found []graphQLError) error {
	if len(found) == 0 {
		return nil
	}
	messages := make([]string, 0, len(found))
	for _, entry := range found {
		switch entry.Type {
		case errorTypeNotFound:
			return fmt.Errorf("%w: %s", ErrNotFound, entry.Message)
		case errorTypeRateLimited:
			return &temporaryError{cause: errors.New(entry.Message)}
		}
		if strings.HasPrefix(entry.Message, internalErrorPrefix) {
			return &temporaryError{cause: errors.New(entry.Message)}
		}
		messages = append(messages, entry.Type+": "+entry.Message)
	}
	return fmt.Errorf("github graphql: %s", strings.Join(messages, "; "))
}

// snippet is the start of a response body, for an error message. The
// body is put on one line, so that a page of HTML stays one line of a log.
func snippet(body []byte) string {
	text := strings.Join(strings.Fields(string(body)), " ")
	if len(text) > errorBodyLimit {
		return text[:errorBodyLimit] + "..."
	}
	return text
}

// commentPage is one page of a thread's comments, with the comments left
// undecoded so that joining pages changes nothing in them.
type commentPage struct {
	PageInfo pageInfo          `json:"pageInfo"`
	Nodes    []json.RawMessage `json:"nodes"`
}

// Thread fetches one issue or pull request and returns the node GitHub
// answered with, as JSON for Decode and for the spool. The comments of the
// thread are complete: the pages after the first are fetched and joined
// into the node.
//
// GitHub fails to render the HTML of some comments, and answers every
// request for their thread with a server failure. Such a thread is
// fetched once more without the HTML of its bodies, which a reader of the
// node then has to do without.
func (c *Client) Thread(ctx context.Context, owner, repo string, number int) (json.RawMessage, error) {
	node, err := c.thread(ctx, owner, repo, number, withHTML)
	if err == nil || !serverFailure(err) {
		return node, err
	}
	c.logf("github: #%d cannot be fetched with its rendered HTML, fetching it without: %v", number, err)
	return c.thread(ctx, owner, repo, number, markdownOnly)
}

// thread fetches one issue or pull request, with the HTML of its bodies
// or without.
func (c *Client) thread(ctx context.Context, owner, repo string, number int, bodies rendering) (json.RawMessage, error) {
	first, further := threadQuery, commentsQuery
	if bodies == markdownOnly {
		first, further = threadQueryPlain, commentsQueryPlain
	}

	// The first request returns the whole thread with one page of each
	// connection.
	var answer struct {
		Repository struct {
			Node json.RawMessage `json:"issueOrPullRequest"`
		} `json:"repository"`
	}
	variables := map[string]any{"owner": owner, "repo": repo, "number": number}
	if err := c.query(ctx, first, variables, &answer); err != nil {
		return nil, fmt.Errorf("fetch #%d: %w", number, err)
	}
	node := answer.Repository.Node
	if len(node) == 0 || string(node) == "null" {
		return nil, fmt.Errorf("fetch #%d: %w", number, ErrNotFound)
	}

	// The node is kept as its fields, so only the comments are rewritten.
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(node, &fields); err != nil {
		return nil, fmt.Errorf("fetch #%d: %w", number, err)
	}
	var id string
	var comments commentPage
	if err := json.Unmarshal(fields["id"], &id); err != nil {
		return nil, fmt.Errorf("fetch #%d: thread has no id: %w", number, err)
	}
	if err := json.Unmarshal(fields[commentsKey], &comments); err != nil {
		return nil, fmt.Errorf("fetch #%d: thread has no comments: %w", number, err)
	}
	if !comments.PageInfo.HasNextPage {
		return node, nil
	}

	// Each further page continues from the cursor of the one before.
	for comments.PageInfo.HasNextPage {
		var next struct {
			Node struct {
				Comments commentPage `json:"comments"`
			} `json:"node"`
		}
		variables := map[string]any{"id": id, "cursor": comments.PageInfo.EndCursor}
		if err := c.query(ctx, further, variables, &next); err != nil {
			return nil, fmt.Errorf("fetch #%d: more comments: %w", number, err)
		}
		comments.Nodes = append(comments.Nodes, next.Node.Comments.Nodes...)
		comments.PageInfo = next.Node.Comments.PageInfo
	}

	// The joined comments take the place of the first page.
	joined, err := json.Marshal(comments)
	if err != nil {
		return nil, err
	}
	fields[commentsKey] = joined
	return json.Marshal(fields)
}

// Update is one thread GitHub lists as updated, and when.
type Update struct {
	Number    int
	UpdatedAt time.Time
}

// UpdatedSince lists the updates of the issues and pull requests updated
// at or after an instant, in ascending order.
func (c *Client) UpdatedSince(ctx context.Context, owner, repo string, since time.Time) ([]Update, error) {
	var updates []Update
	for _, connection := range []string{issuesConnection, pullRequestsConnection} {
		found, err := c.updatedIn(ctx, connection, owner, repo, since)
		if err != nil {
			return nil, fmt.Errorf("list updated %s: %w", connection, err)
		}
		updates = append(updates, found...)
	}

	// A number is listed once, by number.
	slices.SortFunc(updates, func(a, b Update) int {
		return cmp.Compare(a.Number, b.Number)
	})
	return slices.CompactFunc(updates, func(a, b Update) bool {
		return a.Number == b.Number
	}), nil
}

// updatedIn walks one connection from the most recently updated thread
// back to the first thread older than the instant.
func (c *Client) updatedIn(ctx context.Context, connection, owner, repo string, since time.Time) ([]Update, error) {
	query := strings.Replace(updatedQuery, connectionPlaceholder, connection, 1)
	var updates []Update
	var cursor any
	for {
		var answer struct {
			Repository struct {
				Threads struct {
					PageInfo pageInfo `json:"pageInfo"`
					Nodes    []struct {
						Number    int       `json:"number"`
						UpdatedAt time.Time `json:"updatedAt"`
					} `json:"nodes"`
				} `json:"threads"`
			} `json:"repository"`
		}
		variables := map[string]any{"owner": owner, "repo": repo, "cursor": cursor}
		if err := c.query(ctx, query, variables, &answer); err != nil {
			return nil, err
		}

		// The threads come newest first, so the first older one ends
		// the walk.
		page := answer.Repository.Threads
		for _, node := range page.Nodes {
			if node.UpdatedAt.Before(since) {
				return updates, nil
			}
			updates = append(updates, Update{Number: node.Number, UpdatedAt: node.UpdatedAt})
		}
		if !page.PageInfo.HasNextPage {
			return updates, nil
		}
		cursor = page.PageInfo.EndCursor
	}
}
