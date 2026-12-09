package spool

import (
	"errors"
	"testing"
	"time"
)

// TestPutGet checks that a stored thread reads back byte for byte, that
// the spool lists the numbers it holds in order, and that a missing
// thread is ErrAbsent. It stores three threads in a temporary directory.
func TestPutGet(t *testing.T) {
	spool, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	// Threads that land in different shards, stored out of order.
	stored := map[int]string{599827: `{"number":599827}`, 17: `{"number":17}`, 1000: `{"number":1000}`}
	for number, raw := range stored {
		if err := spool.Put(number, []byte(raw)); err != nil {
			t.Fatal(err)
		}
	}

	for number, want := range stored {
		got, err := spool.Get(number)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want {
			t.Errorf("#%d reads back as %q", number, got)
		}
	}
	numbers, err := spool.Numbers()
	if err != nil {
		t.Fatal(err)
	}
	if len(numbers) != 3 || numbers[0] != 17 || numbers[1] != 1000 || numbers[2] != 599827 {
		t.Errorf("numbers = %v", numbers)
	}
	if _, err := spool.Get(5); !errors.Is(err, ErrAbsent) {
		t.Errorf("missing thread: err = %v, want ErrAbsent", err)
	}
}

// TestWatermark checks that a fresh spool has no watermark and that a set
// watermark reads back, also through a second handle on the directory. It
// sets a watermark and opens the directory again.
func TestWatermark(t *testing.T) {
	dir := t.TempDir()
	spool, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := spool.Watermark(); err != nil || ok {
		t.Fatalf("fresh spool: watermark set = %v, err = %v", ok, err)
	}

	mark := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	if err := spool.SetWatermark(mark); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	got, ok, err := reopened.Watermark()
	if err != nil || !ok || !got.Equal(mark) {
		t.Errorf("watermark = %v, set = %v, err = %v", got, ok, err)
	}
}

// TestHas checks that the spool says which threads it holds without
// reading them. It stores one thread and asks about two numbers.
func TestHas(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Put(4242, []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if !store.Has(4242) {
		t.Error("the spool does not have the thread it was given")
	}
	if store.Has(4243) {
		t.Error("the spool has a thread it was never given")
	}
}
