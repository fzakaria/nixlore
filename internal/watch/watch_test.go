package watch

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fzakaria/nixlore/internal/spool"
)

// now is the clock of the tests.
var now = time.Date(2026, 12, 11, 18, 0, 0, 0, time.UTC)

// gateway stands in for the mail gateway of the machine. It records the
// mails it was asked to send, and refuses every mail while refuse is set.
type gateway struct {
	server *httptest.Server
	mails  []mail
	refuse string
}

// newGateway starts the stand-in.
func newGateway(t *testing.T) *gateway {
	t.Helper()
	fake := &gateway{}
	fake.server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if fake.refuse != "" {
			writer.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(writer).Encode(map[string]string{"error": fake.refuse})
			return
		}
		var sent mail
		if err := json.NewDecoder(request.Body).Decode(&sent); err != nil {
			t.Errorf("the gateway got no JSON: %v", err)
		}
		fake.mails = append(fake.mails, sent)
		_, _ = io.WriteString(writer, `{"success": true}`)
	}))
	t.Cleanup(fake.server.Close)
	return fake
}

// syncedSpool returns a spool whose last sync was at the given instant,
// or a spool that was never synced for the zero instant.
func syncedSpool(t *testing.T, at time.Time) *spool.Spool {
	t.Helper()
	store, err := spool.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if at.IsZero() {
		return store
	}
	if err := store.SetWatermark(at); err != nil {
		t.Fatal(err)
	}
	return store
}

// marks returns a directory with a file per part, last touched at the
// instant the part is given with.
func marks(t *testing.T, pushed map[string]time.Time) string {
	t.Helper()
	directory := t.TempDir()
	for part, at := range pushed {
		path := filepath.Join(directory, part)
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	return directory
}

// keys returns the keys of problems, in order.
func keys(problems []Problem) []string {
	found := []string{}
	for _, problem := range problems {
		found = append(found, problem.Key)
	}
	return found
}

// TestCheckSync checks when the sync counts as behind: a spool whose
// watermark is older than SyncPatience is a problem that says how far
// behind, and a spool with a fresh watermark or with none is not.
func TestCheckSync(t *testing.T) {
	cases := []struct {
		name   string
		synced time.Time
		wanted []string
	}{
		{"fresh", now.Add(-5 * time.Minute), []string{}},
		{"at the limit", now.Add(-SyncPatience), []string{}},
		{"behind", now.Add(-47 * time.Minute), []string{keySync}},
		{"never synced", time.Time{}, []string{}},
	}
	for _, test := range cases {
		watcher := Watcher{Spool: syncedSpool(t, test.synced), Now: func() time.Time { return now }}
		problems := watcher.Check(context.Background())
		if strings.Join(keys(problems), ",") != strings.Join(test.wanted, ",") {
			t.Errorf("%s: problems = %v, want %v", test.name, keys(problems), test.wanted)
		}
		if len(problems) == 1 && !strings.Contains(problems[0].Text, "47 minutes") {
			t.Errorf("%s: text = %q", test.name, problems[0].Text)
		}
	}
}

// TestCheckMirror checks when the mirror counts as behind: one problem
// that names the part whose last push is the oldest, when that push is
// older than MirrorPatience. Fresh marks, no marks, and no directory of
// marks at all are no problem, since a site may have no mirror.
func TestCheckMirror(t *testing.T) {
	fresh := now.Add(-10 * time.Minute)
	stale := now.Add(-3 * time.Hour)
	cases := []struct {
		name   string
		marks  string
		wanted string
	}{
		{"fresh", marks(t, map[string]time.Time{"0": fresh, "1": fresh}), ""},
		{"one stale", marks(t, map[string]time.Time{"0": fresh, "1": stale}), "part 1"},
		{"no marks", marks(t, nil), ""},
		{"no directory", filepath.Join(t.TempDir(), "missing"), ""},
		{"not configured", "", ""},
	}
	for _, test := range cases {
		watcher := Watcher{Spool: syncedSpool(t, now), Marks: test.marks, Now: func() time.Time { return now }}
		problems := watcher.Check(context.Background())
		if test.wanted == "" {
			if len(problems) != 0 {
				t.Errorf("%s: problems = %v", test.name, problems)
			}
			continue
		}
		if len(problems) != 1 || problems[0].Key != keyMirror || !strings.Contains(problems[0].Text, test.wanted) {
			t.Errorf("%s: problems = %v, want one about %s", test.name, problems, test.wanted)
		}
	}
}

// TestCheckProbe checks the addresses the watcher asks: an address that
// answers 200 is no problem, one that answers 500 every time is, and one
// that fails once and then answers is not, because a probe is tried
// ProbeAttempts times. The stand-in fails the first request to /flaky.
func TestCheckProbe(t *testing.T) {
	var flaky atomic.Int32
	site := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/down":
			writer.WriteHeader(http.StatusInternalServerError)
		case "/flaky":
			if flaky.Add(1) == 1 {
				writer.WriteHeader(http.StatusBadGateway)
			}
		}
	}))
	defer site.Close()

	watcher := Watcher{
		Spool:  syncedSpool(t, now),
		Probes: []string{site.URL + "/up", site.URL + "/down", site.URL + "/flaky"},
		Now:    func() time.Time { return now },
		Pause:  func(time.Duration) {},
	}
	problems := watcher.Check(context.Background())
	if len(problems) != 1 || problems[0].Key != keyProbe+site.URL+"/down" || !strings.Contains(problems[0].Text, "500") {
		t.Errorf("problems = %v, want one about /down", problems)
	}
	if flaky.Load() != 2 {
		t.Errorf("/flaky was asked %d times, want 2", flaky.Load())
	}
}

// TestDecide checks when a mail goes out, from what was last reported and
// what is wrong now: a new set of problems is reported at once, the same
// set again only after RemindEvery, the end of all problems once, and
// nothing while all is well.
func TestDecide(t *testing.T) {
	sync := Problem{Key: keySync, Text: "the sync is behind"}
	mirror := Problem{Key: keyMirror, Text: "the mirror is behind"}
	earlier := now.Add(-time.Hour)
	cases := []struct {
		name     string
		previous State
		problems []Problem
		wanted   Notice
	}{
		{"all well", State{}, nil, NoNotice},
		{"first problem", State{}, []Problem{sync}, Alarm},
		{"same problem", State{Problems: []string{keySync}, Reported: earlier}, []Problem{sync}, NoNotice},
		{"one more", State{Problems: []string{keySync}, Reported: earlier}, []Problem{sync, mirror}, Alarm},
		{"one fewer", State{Problems: []string{keyMirror, keySync}, Reported: earlier}, []Problem{sync}, Alarm},
		{"still wrong a day on", State{Problems: []string{keySync}, Reported: now.Add(-RemindEvery)}, []Problem{sync}, Reminder},
		{"over", State{Problems: []string{keySync}, Reported: earlier}, nil, Recovered},
	}
	for _, test := range cases {
		notice, next := Decide(test.previous, test.problems, now)
		if notice != test.wanted {
			t.Errorf("%s: notice = %v, want %v", test.name, notice, test.wanted)
		}

		// A mail moves the instant of the last report, silence keeps it.
		wantedReport := test.previous.Reported
		if test.wanted != NoNotice {
			wantedReport = now
		}
		if !next.Reported.Equal(wantedReport) {
			t.Errorf("%s: reported = %v, want %v", test.name, next.Reported, wantedReport)
		}
		if strings.Join(next.Problems, ",") != strings.Join(keys(test.problems), ",") {
			t.Errorf("%s: remembered %v, want %v", test.name, next.Problems, keys(test.problems))
		}
	}
}

// TestRun checks a watcher over several runs against the stand-in for the
// gateway: a spool that falls behind is mailed about once, with the
// recipient and the problem in the mail, a run that finds the same says
// nothing, and the run after the sync caught up mails that all is well.
func TestRun(t *testing.T) {
	fake := newGateway(t)
	store := syncedSpool(t, now.Add(-2*time.Hour))
	watcher := Watcher{
		Spool:   store,
		State:   filepath.Join(t.TempDir(), "watch.json"),
		Gateway: fake.server.URL,
		To:      "owner@example.com",
		Name:    "nixlore.example",
		Now:     func() time.Time { return now },
	}

	for range 2 {
		if err := watcher.Run(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if len(fake.mails) != 1 {
		t.Fatalf("%d mails after two runs with one problem, want 1", len(fake.mails))
	}
	alarm := fake.mails[0]
	if alarm.To != "owner@example.com" || !strings.Contains(alarm.Subject, "nixlore.example") || !strings.Contains(alarm.Body, "2 hours") {
		t.Errorf("alarm = %+v", alarm)
	}

	if err := store.SetWatermark(now); err != nil {
		t.Fatal(err)
	}
	if err := watcher.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(fake.mails) != 2 || !strings.Contains(fake.mails[1].Subject, "all is well") {
		t.Errorf("mails = %+v, want a second one that all is well", fake.mails)
	}
}

// TestRunKeepsUnsentReport checks that a mail the gateway refused is not
// counted as sent: the run fails with the gateway's reason, and the next
// run, with the gateway willing, sends the mail.
func TestRunKeepsUnsentReport(t *testing.T) {
	fake := newGateway(t)
	fake.refuse = "recipient not allowed"
	watcher := Watcher{
		Spool:   syncedSpool(t, now.Add(-2*time.Hour)),
		State:   filepath.Join(t.TempDir(), "watch.json"),
		Gateway: fake.server.URL,
		To:      "owner@example.com",
		Now:     func() time.Time { return now },
	}

	err := watcher.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "recipient not allowed") {
		t.Fatalf("err = %v, want the gateway's reason", err)
	}

	fake.refuse = ""
	if err := watcher.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(fake.mails) != 1 {
		t.Errorf("%d mails, want the one that was refused before", len(fake.mails))
	}
}
