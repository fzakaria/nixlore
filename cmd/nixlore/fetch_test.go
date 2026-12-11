package main

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// TestTallyVerdict checks when a fetch counts as failed. A run that stored
// some threads and skipped others succeeded: one thread GitHub cannot
// serve must not hold up the rest, as #331833 held up every sync for
// three hours. A run that skipped one thread and had no other succeeded
// too, since one thread says nothing about GitHub. A run that stored
// nothing and skipped several failed: then GitHub itself is likely down,
// and the run is worth repeating.
func TestTallyVerdict(t *testing.T) {
	cause := errors.New("github answered 502 Bad Gateway")

	// Nothing to do, and everything done.
	for _, clean := range []tally{{}, {stored: 3}} {
		if err := clean.verdict(); err != nil {
			t.Errorf("%+v: %v, want no error", clean, err)
		}
	}

	// One thread skipped beside two stored.
	mixed := tally{stored: 2}
	mixed.skip(331833, cause)
	mixed.skip(331834, cause)
	if err := mixed.verdict(); err != nil {
		t.Errorf("a run that stored threads failed: %v", err)
	}
	if len(mixed.skipped) != 2 || mixed.skipped[0] != 331833 {
		t.Errorf("skipped = %v", mixed.skipped)
	}

	// One thread skipped, alone.
	alone := tally{}
	alone.skip(331833, cause)
	if err := alone.verdict(); err != nil {
		t.Errorf("a run of one thread that was skipped failed: %v", err)
	}

	// Several threads skipped and none stored.
	none := tally{}
	none.skip(7, cause)
	none.skip(8, errors.New("another"))
	err := none.verdict()
	if err == nil || !errors.Is(err, cause) || !strings.Contains(err.Error(), "2") {
		t.Errorf("verdict = %v, want the first cause and the count of 2", err)
	}
}

// TestTallyHoldsWatermark checks whether a sync that skipped a thread
// leaves its watermark where it is, so that the next sync lists and
// fetches the thread again. The watermark is held while it is younger
// than the patience of the sync, and let go after: a thread that cannot
// be fetched for that long is given up, or every sync would list an ever
// longer stretch of time.
func TestTallyHoldsWatermark(t *testing.T) {
	started := time.Date(2026, 12, 11, 2, 0, 0, 0, time.UTC)
	skipped := tally{stored: 4}
	skipped.skip(331833, errors.New("502"))

	cases := []struct {
		name  string
		run   tally
		mark  time.Time
		known bool
		want  bool
	}{
		{"nothing skipped", tally{stored: 4}, started.Add(-time.Minute), true, false},
		{"skipped a minute after the watermark", skipped, started.Add(-time.Minute), true, true},
		{"skipped, the watermark out of patience", skipped, started.Add(-skipPatience - time.Minute), true, false},
		{"skipped, no watermark yet", skipped, time.Time{}, false, false},
	}
	for _, test := range cases {
		if got := test.run.holdsWatermark(test.mark, test.known, started); got != test.want {
			t.Errorf("%s: holds the watermark = %v, want %v", test.name, got, test.want)
		}
	}
}
