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

// TestProbeNamesItsClient checks that a probe names the machine itself as
// the client of its request, in the header Anubis reads the client from.
// Anubis refuses a request that names no client. The stand-in answers
// 200 only to a request that names one.
func TestProbeNamesItsClient(t *testing.T) {
	site := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get(clientHeader) == "" {
			writer.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer site.Close()

	watcher := Watcher{
		Spool:  syncedSpool(t, now),
		Probes: []string{site.URL},
		Now:    func() time.Time { return now },
		Pause:  func(time.Duration) {},
	}
	if problems := watcher.Check(context.Background()); len(problems) != 0 {
		t.Errorf("problems = %v, want none", problems)
	}
}

// TestDecide checks when a mail goes out, from what the owner was last
// told and what is wrong now: a problem the owner was not told of is
// reported at once, the same problems again only after RemindEvery, a
// problem that comes back before the owner was told that all is well is
// not reported again, and the end of all problems is reported once, after
// all has been well for CalmFor.
func TestDecide(t *testing.T) {
	sync := Problem{Key: keySync, Text: "the sync is behind"}
	mirror := Problem{Key: keyMirror, Text: "the mirror is behind"}
	earlier := now.Add(-time.Hour)
	recently := now.Add(-CalmFor / 2)
	longAgo := now.Add(-CalmFor)
	both := []string{keyMirror, keySync}
	cases := []struct {
		name     string
		previous State
		problems []Problem
		wanted   Notice

		// told are the problems the owner counts as told of after the
		// run, and troubled says whether the run saw a problem.
		told     []string
		troubled bool
	}{
		{"all well", State{}, nil, NoNotice, nil, false},
		{"first problem", State{}, []Problem{sync}, Alarm, []string{keySync}, true},
		{"same problem", State{Problems: []string{keySync}, Reported: earlier, Troubled: earlier}, []Problem{sync}, NoNotice, []string{keySync}, true},
		{"one more", State{Problems: []string{keySync}, Reported: earlier, Troubled: earlier}, []Problem{sync, mirror}, Alarm, both, true},
		{"one fewer", State{Problems: both, Reported: earlier, Troubled: earlier}, []Problem{sync}, NoNotice, both, true},
		{"still wrong a day on", State{Problems: []string{keySync}, Reported: now.Add(-RemindEvery), Troubled: earlier}, []Problem{sync}, Reminder, []string{keySync}, true},
		{"over a moment ago", State{Problems: []string{keySync}, Reported: earlier, Troubled: recently}, nil, NoNotice, []string{keySync}, false},
		{"back before the calm", State{Problems: []string{keySync}, Reported: earlier, Troubled: recently}, []Problem{sync}, NoNotice, []string{keySync}, true},
		{"over for long enough", State{Problems: []string{keySync}, Reported: earlier, Troubled: longAgo}, nil, Recovered, nil, false},
		{"over, from a state without the instant", State{Problems: []string{keySync}, Reported: earlier}, nil, Recovered, nil, false},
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
		if strings.Join(next.Problems, ",") != strings.Join(test.told, ",") {
			t.Errorf("%s: remembered %v, want %v", test.name, next.Problems, test.told)
		}

		// A run that saw a problem moves the instant of the last
		// trouble, a run that saw none keeps it.
		wantedTrouble := test.previous.Troubled
		if test.troubled {
			wantedTrouble = now
		}
		if !next.Troubled.Equal(wantedTrouble) {
			t.Errorf("%s: troubled = %v, want %v", test.name, next.Troubled, wantedTrouble)
		}
	}
}

// TestRun checks a watcher over several runs against the stand-in for the
// gateway: a spool that falls behind is mailed about once, with the
// recipient and the problem in the mail, a run that finds the same says
// nothing, a run right after the sync caught up says nothing either, and
// a run CalmFor later mails that all is well.
func TestRun(t *testing.T) {
	fake := newGateway(t)
	store := syncedSpool(t, now.Add(-2*time.Hour))
	clock := now
	watcher := Watcher{
		Spool:   store,
		State:   filepath.Join(t.TempDir(), "watch.json"),
		Gateway: fake.server.URL,
		To:      "owner@example.com",
		Name:    "nixlore.example",
		Now:     func() time.Time { return clock },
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

	// The sync catches up, and the watcher waits before it says so.
	if err := store.SetWatermark(clock); err != nil {
		t.Fatal(err)
	}
	if err := watcher.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(fake.mails) != 1 {
		t.Fatalf("mails = %+v, want none right after the sync caught up", fake.mails[1:])
	}

	// All has been well for CalmFor.
	clock = clock.Add(CalmFor)
	if err := store.SetWatermark(clock); err != nil {
		t.Fatal(err)
	}
	if err := watcher.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(fake.mails) != 2 || !strings.Contains(fake.mails[1].Subject, "all is well") {
		t.Errorf("mails = %+v, want a second one that all is well", fake.mails)
	}
}

// TestRunFlapping checks a watcher of a site that goes away and comes
// back every few minutes, as a site under too much load does. The site of
// the test answers every other run over two hours, and the owner gets one
// mail for all of that, then one more after the site has answered for
// CalmFor.
func TestRunFlapping(t *testing.T) {
	const (
		// between is the time from one run to the next.
		between = 5 * time.Minute

		// flappingRuns is how many runs the site goes up and down for.
		flappingRuns = 24
	)
	fake := newGateway(t)
	var down atomic.Bool
	site := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if down.Load() {
			writer.WriteHeader(http.StatusBadGateway)
		}
	}))
	t.Cleanup(site.Close)
	clock := now
	watcher := Watcher{
		Spool:   syncedSpool(t, time.Time{}),
		Probes:  []string{site.URL},
		State:   filepath.Join(t.TempDir(), "watch.json"),
		Gateway: fake.server.URL,
		To:      "owner@example.com",
		Now:     func() time.Time { return clock },
		Pause:   func(time.Duration) {},
	}

	// The site is away at every other run.
	for run := range flappingRuns {
		down.Store(run%2 == 0)
		if err := watcher.Run(context.Background()); err != nil {
			t.Fatal(err)
		}
		clock = clock.Add(between)
	}
	if len(fake.mails) != 1 {
		t.Fatalf("%d mails while the site went up and down, want 1", len(fake.mails))
	}

	// The site stays up, and the mail that all is well comes once.
	down.Store(false)
	for range int(CalmFor/between) + 2 {
		if err := watcher.Run(context.Background()); err != nil {
			t.Fatal(err)
		}
		clock = clock.Add(between)
	}
	if len(fake.mails) != 2 || !strings.Contains(fake.mails[1].Subject, "all is well") {
		t.Errorf("mails = %+v, want one alarm and one mail that all is well", fake.mails)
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
