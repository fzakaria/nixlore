package github

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestThreadsConcurrently checks that several threads are asked for at the
// same time, that every thread reaches the handler exactly once, and that
// the handler never runs twice at once. The fake endpoint holds each
// request until as many requests as there are workers are in flight.
func TestThreadsConcurrently(t *testing.T) {
	const workers = 4
	numbers := []int{11, 12, 13, 14, 15, 16, 17, 18}

	// Each request waits for the others of its group of four.
	var gate sync.Mutex
	arrived := 0
	release := make(chan struct{})
	_, client := newFakeGitHub(t, func(incoming request) (int, string) {
		gate.Lock()
		arrived++
		if arrived%workers == 0 {
			close(release)
			release = make(chan struct{})
			gate.Unlock()
		} else {
			wait := release
			gate.Unlock()
			select {
			case <-wait:
			case <-time.After(5 * time.Second):
				return http.StatusInternalServerError, "requests did not run concurrently"
			}
		}
		number := int(incoming.Variables["number"].(float64))
		node, _ := json.Marshal(map[string]any{
			"__typename": "Issue",
			"id":         "I_test",
			"number":     number,
			"comments":   map[string]any{"pageInfo": map[string]any{"hasNextPage": false}, "nodes": []any{}},
		})
		return http.StatusOK, threadAnswer(string(node))
	})

	var handled []int
	var inHandler atomic.Int32
	err := client.Threads(context.Background(), "NixOS", "nixpkgs", numbers, workers, func(number int, raw json.RawMessage, err error) error {
		if inHandler.Add(1) != 1 {
			t.Error("the handler ran twice at once")
		}
		defer inHandler.Add(-1)
		if err != nil {
			t.Errorf("#%d: %v", number, err)
		}
		handled = append(handled, number)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(handled)
	if !slices.Equal(handled, numbers) {
		t.Errorf("handled %v, want %v", handled, numbers)
	}
}

// TestThreadsStopsOnHandlerError checks that an error from the handler
// ends the run and comes back, and that a thread GitHub does not have is
// the handler's to judge. The fake endpoint knows no thread at all.
func TestThreadsStopsOnHandlerError(t *testing.T) {
	const notFound = `{"data":{"repository":{"issueOrPullRequest":null}},
		"errors":[{"type":"NOT_FOUND","message":"Could not resolve to an issue or pull request."}]}`
	_, client := newFakeGitHub(t, func(request) (int, string) {
		return http.StatusOK, notFound
	})

	stop := errors.New("stop here")
	calls := 0
	err := client.Threads(context.Background(), "NixOS", "nixpkgs", []int{1, 2, 3, 4, 5, 6}, 2, func(number int, raw json.RawMessage, err error) error {
		calls++
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("#%d: err = %v, want ErrNotFound", number, err)
		}
		return stop
	})
	if !errors.Is(err, stop) {
		t.Errorf("err = %v, want the handler's error", err)
	}
	if calls != 1 {
		t.Errorf("the handler ran %d times after it asked to stop", calls)
	}
}
