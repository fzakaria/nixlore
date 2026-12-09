package github

import (
	"context"
	"encoding/json"
	"sync"
)

// ThreadHandler gets the answer for one thread: the raw node, or the
// error of asking for it. An error the handler returns ends the run.
type ThreadHandler func(number int, raw json.RawMessage, err error) error

// fetched is the answer for one thread, on its way to the handler.
type fetched struct {
	number int
	raw    json.RawMessage
	err    error
}

// Threads asks for many threads, several at a time, and hands each answer
// to the handler. The handler runs on the caller's goroutine, one answer
// at a time, in the order the answers arrive, so the handler may write to
// files without locking. Threads returns the first error the handler
// returns, after the requests in flight have ended.
func (c *Client) Threads(ctx context.Context, owner, repo string, numbers []int, workers int, handle ThreadHandler) error {
	if workers < 1 {
		workers = 1
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// The workers take numbers from one channel and put answers on
	// another. A cancelled context empties neither: the feeder and the
	// workers leave by themselves.
	pending := make(chan int)
	answers := make(chan fetched)
	go func() {
		defer close(pending)
		for _, number := range numbers {
			select {
			case pending <- number:
			case <-ctx.Done():
				return
			}
		}
	}()
	var running sync.WaitGroup
	for range workers {
		running.Go(func() {
			for number := range pending {
				raw, err := c.Thread(ctx, owner, repo, number)
				select {
				case answers <- fetched{number: number, raw: raw, err: err}:
				case <-ctx.Done():
					return
				}
			}
		})
	}
	go func() {
		running.Wait()
		close(answers)
	}()

	// The first error of the handler cancels what is left. The answers
	// that still arrive are dropped.
	var failure error
	for answer := range answers {
		if failure != nil {
			continue
		}
		if err := handle(answer.number, answer.raw, answer.err); err != nil {
			failure = err
			cancel()
		}
	}
	return failure
}
