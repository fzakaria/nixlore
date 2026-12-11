package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// fakeGitHub is a GraphQL endpoint that answers each request with what
// its handler returns: a status and a body.
type fakeGitHub struct {
	server   *httptest.Server
	requests atomic.Int32
}

// request is what a handler of fakeGitHub sees of one GraphQL request.
type request struct {
	Query     string         `json:"query"`
	Variables map[string]any `json:"variables"`

	// Count is how many requests came before this one, plus one.
	Count int `json:"-"`
}

// newFakeGitHub starts the endpoint and returns a client that talks to it
// and never really sleeps.
func newFakeGitHub(t *testing.T, handler func(request) (int, string)) (*fakeGitHub, *Client) {
	t.Helper()
	fake := &fakeGitHub{}
	fake.server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, incoming *http.Request) {
		// Every request has to carry the token.
		if incoming.Header.Get("Authorization") != "Bearer test-token" {
			writer.WriteHeader(http.StatusUnauthorized)
			return
		}
		body, _ := io.ReadAll(incoming.Body)
		var parsed request
		if err := json.Unmarshal(body, &parsed); err != nil {
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		parsed.Count = int(fake.requests.Add(1))
		status, answer := handler(parsed)
		writer.WriteHeader(status)
		_, _ = io.WriteString(writer, answer)
	}))
	t.Cleanup(fake.server.Close)

	client := &Client{Endpoint: fake.server.URL, Token: "test-token"}
	client.sleep = func(context.Context, time.Duration) error { return nil }
	return fake, client
}

// threadAnswer wraps a thread node the way GitHub wraps it.
func threadAnswer(node string) string {
	return `{"data":{"rateLimit":{"remaining":4000,"resetAt":"2026-12-09T11:00:00Z"},"repository":{"issueOrPullRequest":` + node + `}}}`
}

// TestThreadFollowsComments checks that a thread with more comments than
// one page comes back with all of them, in order, as one node. The fake
// endpoint serves two comments in the first answer and one in the second.
func TestThreadFollowsComments(t *testing.T) {
	const firstPage = `{"__typename":"Issue","id":"I_node","number":17,"title":"t","createdAt":"2026-12-09T10:00:00Z",
		"comments":{"pageInfo":{"hasNextPage":true,"endCursor":"cursor-1"},
		"nodes":[{"databaseId":4900000001,"body":"one"},{"databaseId":4900000002,"body":"two"}]}}`
	const secondPage = `{"data":{"rateLimit":{"remaining":4000,"resetAt":"2026-12-09T11:00:00Z"},"node":{
		"comments":{"pageInfo":{"hasNextPage":false,"endCursor":"cursor-2"},
		"nodes":[{"databaseId":4900000003,"body":"three"}]}}}}`

	fake, client := newFakeGitHub(t, func(incoming request) (int, string) {
		// The second request has to continue from the first page's cursor.
		if incoming.Count == 1 {
			return http.StatusOK, threadAnswer(firstPage)
		}
		if incoming.Variables["cursor"] != "cursor-1" || incoming.Variables["id"] != "I_node" {
			return http.StatusBadRequest, ""
		}
		return http.StatusOK, secondPage
	})

	raw, err := client.Thread(context.Background(), "NixOS", "nixpkgs", 17)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode("NixOS", "nixpkgs", raw)
	if err != nil {
		t.Fatal(err)
	}

	var bodies []string
	for _, comment := range decoded.Comments {
		bodies = append(bodies, comment.Body)
	}
	if strings.Join(bodies, " ") != "one two three" {
		t.Errorf("comments = %v", bodies)
	}
	if decoded.Comments[2].ID != 4900000003 {
		t.Errorf("a comment ID lost precision: %d", decoded.Comments[2].ID)
	}
	if len(decoded.Truncated) != 0 {
		t.Errorf("truncated = %v", decoded.Truncated)
	}
	if fake.requests.Load() != 2 {
		t.Errorf("made %d requests, want 2", fake.requests.Load())
	}
}

// TestThreadNotFound checks that a number GitHub has no issue or pull
// request for is ErrNotFound, which the fetcher skips. The fake endpoint
// answers the way GitHub does for such a number.
func TestThreadNotFound(t *testing.T) {
	const answer = `{"data":{"repository":{"issueOrPullRequest":null}},
		"errors":[{"type":"NOT_FOUND","message":"Could not resolve to an issue or pull request with the number of 5."}]}`
	_, client := newFakeGitHub(t, func(request) (int, string) {
		return http.StatusOK, answer
	})

	_, err := client.Thread(context.Background(), "NixOS", "nixpkgs", 5)
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

// TestRetry checks that a failure GitHub says is temporary is tried again,
// and that a failure it does not is returned. The fake endpoint fails the
// first request with 502 and answers the second.
func TestRetry(t *testing.T) {
	const node = `{"__typename":"Issue","id":"I_node","number":17,"comments":{"pageInfo":{"hasNextPage":false},"nodes":[]}}`
	fake, client := newFakeGitHub(t, func(incoming request) (int, string) {
		if incoming.Count == 1 {
			return http.StatusBadGateway, "bad gateway"
		}
		return http.StatusOK, threadAnswer(node)
	})
	if _, err := client.Thread(context.Background(), "NixOS", "nixpkgs", 17); err != nil {
		t.Fatalf("a 502 was not retried: %v", err)
	}
	if fake.requests.Load() != 2 {
		t.Errorf("made %d requests, want 2", fake.requests.Load())
	}

	// A GraphQL error that is not about a missing thread is final.
	_, broken := newFakeGitHub(t, func(request) (int, string) {
		return http.StatusOK, `{"errors":[{"type":"FORBIDDEN","message":"no"}]}`
	})
	if _, err := broken.Thread(context.Background(), "NixOS", "nixpkgs", 17); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want a GraphQL error", err)
	}
}

// TestUpdatedSince checks that the listing returns the threads updated at
// or after an instant, issues and pull requests both, and stops paging at
// the first older one. The fake endpoint serves two pages of issues, of
// which the second is never needed, and one of pull requests.
func TestUpdatedSince(t *testing.T) {
	page := func(nodes string, more bool) string {
		next := "false"
		if more {
			next = "true"
		}
		return `{"data":{"rateLimit":{"remaining":4000,"resetAt":"2026-12-09T11:00:00Z"},"repository":{"threads":{
			"pageInfo":{"hasNextPage":` + next + `,"endCursor":"next"},"nodes":[` + nodes + `]}}}}`
	}
	fake, client := newFakeGitHub(t, func(incoming request) (int, string) {
		isIssues := strings.Contains(incoming.Query, "threads: issues(")
		if isIssues && incoming.Variables["cursor"] == nil {
			return http.StatusOK, page(`{"number":30,"updatedAt":"2026-12-09T12:00:00Z"},{"number":20,"updatedAt":"2026-12-09T09:00:00Z"}`, true)
		}
		if isIssues {
			return http.StatusInternalServerError, "the second page of issues is not needed"
		}
		return http.StatusOK, page(`{"number":31,"updatedAt":"2026-12-09T10:00:00Z"}`, false)
	})

	since := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	updates, err := client.UpdatedSince(context.Background(), "NixOS", "nixpkgs", since)
	if err != nil {
		t.Fatal(err)
	}
	if len(updates) != 2 || updates[0].Number != 30 || updates[1].Number != 31 {
		t.Errorf("updates = %v, want #30 and #31", updates)
	}

	// Each update says when GitHub last saw the thread change, which is
	// what lets a later run skip a thread that has not changed since.
	if want := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC); len(updates) == 2 && !updates[0].UpdatedAt.Equal(want) {
		t.Errorf("#30 updated at %s, want %s", updates[0].UpdatedAt, want)
	}
	if fake.requests.Load() != 2 {
		t.Errorf("made %d requests, want 2", fake.requests.Load())
	}
}

// TestReserve checks that a client waits for the budget to reset once the
// budget is down to the client's reserve, and not before. A backfill keeps
// a large reserve so the sync that shares its token is never starved. The
// fake endpoint reports 900 points left; the test counts the waits.
func TestReserve(t *testing.T) {
	const answer = `{"data":{"rateLimit":{"remaining":900,"resetAt":"2026-12-09T11:00:00Z"},
		"repository":{"threads":{"pageInfo":{"hasNextPage":false},"nodes":[]}}}}`
	for reserve, wantWaits := range map[int]int{0: 0, 500: 0, 1000: 2} {
		_, client := newFakeGitHub(t, func(request) (int, string) {
			return http.StatusOK, answer
		})
		waits := 0
		client.sleep = func(context.Context, time.Duration) error {
			waits++
			return nil
		}
		client.Reserve = reserve

		// One listing asks twice: for issues and for pull requests.
		if _, err := client.UpdatedSince(context.Background(), "NixOS", "nixpkgs", time.Now()); err != nil {
			t.Fatal(err)
		}
		if waits != wantWaits {
			t.Errorf("reserve %d: waited %d times, want %d", reserve, waits, wantWaits)
		}
	}
}

// TestRetryInternalError checks that the failure GitHub reports as
// "Something went wrong while executing your query" is tried again. GitHub
// answers so with status 200 and an error that has no type, when the fault
// is its own. The fake endpoint fails the first request that way and
// answers the second, and the client's log names the failure.
func TestRetryInternalError(t *testing.T) {
	const node = `{"__typename":"Issue","id":"I_node","number":17,"comments":{"pageInfo":{"hasNextPage":false},"nodes":[]}}`
	const failure = "{\"errors\":[{\"message\":\"Something went wrong while executing your query on 2026-12-10T20:50:21Z. Please include `C2B0:1A7674` when reporting this issue.\"}]}"
	fake, client := newFakeGitHub(t, func(incoming request) (int, string) {
		if incoming.Count == 1 {
			return http.StatusOK, failure
		}
		return http.StatusOK, threadAnswer(node)
	})
	var logged []string
	client.Logf = func(format string, arguments ...any) {
		logged = append(logged, fmt.Sprintf(format, arguments...))
	}
	if _, err := client.Thread(context.Background(), "NixOS", "nixpkgs", 17); err != nil {
		t.Fatalf("GitHub's own failure was not retried: %v", err)
	}
	if fake.requests.Load() != 2 {
		t.Errorf("made %d requests, want 2", fake.requests.Load())
	}
	if len(logged) != 1 || !strings.Contains(logged[0], "Something went wrong") || !strings.Contains(logged[0], "attempt 1 of 4") {
		t.Errorf("logged %q, want one line about the failed attempt", logged)
	}
}

// TestReserveLogged checks that a client says so when the client stops to
// wait for the hourly budget, with what is left, the reserve and the
// instant of the reset, and says nothing while the budget is above the
// reserve. The fake endpoint reports 900 points left.
func TestReserveLogged(t *testing.T) {
	const answer = `{"data":{"rateLimit":{"remaining":900,"resetAt":"2026-12-09T11:00:00Z"},
		"repository":{"threads":{"pageInfo":{"hasNextPage":false},"nodes":[]}}}}`
	for reserve, waits := range map[int]bool{500: false, 1000: true} {
		_, client := newFakeGitHub(t, func(request) (int, string) {
			return http.StatusOK, answer
		})
		client.Reserve = reserve
		var logged []string
		client.Logf = func(format string, arguments ...any) {
			logged = append(logged, fmt.Sprintf(format, arguments...))
		}
		if _, err := client.UpdatedSince(context.Background(), "NixOS", "nixpkgs", time.Now()); err != nil {
			t.Fatal(err)
		}
		if !waits {
			if len(logged) != 0 {
				t.Errorf("reserve %d: logged %q above the reserve", reserve, logged)
			}
			continue
		}
		if len(logged) == 0 {
			t.Errorf("reserve %d: waited without a word", reserve)
			continue
		}
		for _, wanted := range []string{"900 points", "reserve of 1000", "2026-12-09T11:00:00Z"} {
			if !strings.Contains(logged[0], wanted) {
				t.Errorf("reserve %d: %q lacks %q", reserve, logged[0], wanted)
			}
		}
	}
}

// TestThreadWithoutRenderedHTML checks that a thread GitHub cannot render
// is fetched without its rendered HTML. GitHub answers 502 for some
// threads whenever the HTML of a comment is asked for, and answers the
// same thread when only the Markdown is. The fake endpoint fails every
// request that names the HTML field, as GitHub did for #331833. The
// client gives the full request its usual attempts, then asks once more
// without the field, and says so in its log.
func TestThreadWithoutRenderedHTML(t *testing.T) {
	const node = `{"__typename":"Issue","id":"I_node","number":17,"comments":{"pageInfo":{"hasNextPage":false},"nodes":[]}}`
	fake, client := newFakeGitHub(t, func(incoming request) (int, string) {
		if strings.Contains(incoming.Query, "bodyHTML") {
			return http.StatusBadGateway, "bad gateway"
		}
		return http.StatusOK, threadAnswer(node)
	})
	var logged []string
	client.Logf = func(format string, arguments ...any) {
		logged = append(logged, fmt.Sprintf(format, arguments...))
	}
	if _, err := client.Thread(context.Background(), "NixOS", "nixpkgs", 17); err != nil {
		t.Fatalf("the thread was not fetched without its HTML: %v", err)
	}
	if want := int32(maxAttempts + 1); fake.requests.Load() != want {
		t.Errorf("made %d requests, want %d", fake.requests.Load(), want)
	}
	if last := logged[len(logged)-1]; !strings.Contains(last, "#17") || !strings.Contains(last, "without") {
		t.Errorf("the last line logged is %q, want word of the fetch without HTML", last)
	}

	// A failure that is not GitHub's own is not answered that way.
	refused, forbidden := newFakeGitHub(t, func(request) (int, string) {
		return http.StatusUnauthorized, "bad credentials"
	})
	if _, err := forbidden.Thread(context.Background(), "NixOS", "nixpkgs", 17); err == nil {
		t.Error("a refused request succeeded")
	}
	if refused.requests.Load() != 1 {
		t.Errorf("a refused request was made %d times, want once", refused.requests.Load())
	}
}

// TestSnippet checks that the part of an error response quoted in a
// message is one line. GitHub's 502 is a page of HTML over seven lines,
// which filled the journal with a line of markup each.
func TestSnippet(t *testing.T) {
	const page = "<html>\r\n<head><title>502 Bad Gateway</title></head>\r\n<body>\r\n<center><h1>502 Bad Gateway</h1></center>\r\n</body>\r\n</html>\r\n"
	const want = "<html> <head><title>502 Bad Gateway</title></head> <body> <center><h1>502 Bad Gateway</h1></center> </body> </html>"
	if got := snippet([]byte(page)); got != want {
		t.Errorf("snippet = %q, want %q", got, want)
	}
}
