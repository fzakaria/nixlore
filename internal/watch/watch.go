// Package watch looks at an archive that runs unattended and mails its
// owner when the archive stops keeping up: when the sync with GitHub
// falls behind, when the pushes to the mirror stop, and when the site
// does not answer.
//
// A watcher runs from a timer, looks once, and mails only about a
// problem the owner was not told of yet, so a problem that lasts a night
// is one mail and not a hundred. A problem that goes away and comes back
// is one mail as well: the owner is told that all is well only after all
// has been well for CalmFor.
package watch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fzakaria/nixlore/internal/spool"
)

const (
	// SyncPatience is how old the spool's watermark may be. The sync
	// runs every minute, so a watermark this old means that many syncs
	// in a row have failed or that none has run.
	SyncPatience = 30 * time.Minute

	// MirrorPatience is how old the last push of a part may be. The
	// site stops sending clones to the mirror at the same age.
	MirrorPatience = time.Hour

	// RemindEvery is how long after a mail the same problems are mailed
	// again, while they last.
	RemindEvery = 24 * time.Hour

	// CalmFor is how long all must have been well before the owner is
	// told so. A site under too much load goes away and comes back
	// every few minutes, and is one problem, not a problem per absence.
	CalmFor = time.Hour

	// ProbeAttempts is how often an address is asked before it counts
	// as not answering. A site that restarts is away for a moment.
	ProbeAttempts = 3

	// probePause is the wait between two attempts of a probe, and
	// probeTimeout bounds one attempt.
	probePause   = 5 * time.Second
	probeTimeout = 10 * time.Second

	// clientHeader is the header Anubis, which stands in front of the
	// site, reads the client of a request from, and loopback is the
	// client a probe names: the machine itself. Anubis refuses a request
	// that names no client, and no proxy stands between a probe and
	// Anubis to name one. X-Forwarded-For would not do: Anubis drops a
	// loopback address from that header.
	clientHeader = "X-Real-IP"
	loopback     = "127.0.0.1"

	// sendTimeout bounds the request to the mail gateway.
	sendTimeout = 30 * time.Second

	// answerLimit bounds how much of the gateway's answer is read.
	answerLimit = 64 * 1024

	// The keys problems are remembered by between runs. The key of a
	// probe ends in the address the probe asks.
	keySync   = "sync"
	keyMirror = "mirror"
	keyProbe  = "probe "

	// The commands a mail names for a closer look.
	syncHint   = "journalctl -u nixlore-sync.service -n 30"
	mirrorHint = "journalctl -u nixlore-mirror.service -n 30"
	siteHint   = "systemctl status nixlore-web.service nixlore-httpd.service"

	// instantLayout is how a mail writes an instant, in UTC.
	instantLayout = "2006-01-02 15:04 UTC"

	// stateMode is the mode of the file that remembers the last report.
	stateMode = 0o644

	// The spans from which an age is worded in hours and in days.
	hoursFrom = time.Hour
	daysFrom  = 48 * time.Hour
	day       = 24 * time.Hour
)

// Problem is one thing that is wrong with the archive.
type Problem struct {
	// Key names the problem between runs: two runs that find the same
	// keys have found the same problems.
	Key string

	// Title says what is wrong in a few words, for the subject of a
	// mail.
	Title string

	// Text says what is wrong, since when, and where to look.
	Text string
}

// Notice is the kind of mail a run sends.
type Notice int

const (
	// NoNotice is no mail: all is well, or nothing changed.
	NoNotice Notice = iota

	// Alarm reports problems of which the owner was not told at least
	// one.
	Alarm

	// Reminder reports the same problems again after RemindEvery.
	Reminder

	// Recovered reports that the problems the owner was told of have
	// been over for CalmFor.
	Recovered
)

// State is what a watcher remembers between runs.
type State struct {
	// Problems are the keys of the problems the owner was told of and
	// not yet told are over, in order.
	Problems []string `json:"problems"`

	// Reported is when the last mail was sent.
	Reported time.Time `json:"reported"`

	// Troubled is when a run last found a problem.
	Troubled time.Time `json:"troubled"`
}

// mail is what the gateway is asked to send.
type mail struct {
	To      string `json:"to"`
	Subject string `json:"subject"`
	Body    string `json:"body"`
}

// Watcher looks at one archive.
type Watcher struct {
	// Spool is the spool whose watermark says how far the sync is.
	Spool *spool.Spool

	// Marks is the directory with a file per mirrored part, touched
	// after each push of the part. Empty means the archive has no
	// mirror.
	Marks string

	// Probes are addresses that must answer 200.
	Probes []string

	// State is the file the last report is remembered in.
	State string

	// Gateway is the address mails are posted to, and To who gets them.
	Gateway string
	To      string

	// Name names the archive in the subject of a mail.
	Name string

	// Now is the clock. Nil means time.Now.
	Now func() time.Time

	// Pause waits between two attempts of a probe. Nil means
	// time.Sleep.
	Pause func(time.Duration)

	// Logf reports what a run found and did. Nil means silence.
	Logf func(format string, args ...any)
}

// now reads the clock of the watcher.
func (w Watcher) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

// logf reports one line, if anybody listens.
func (w Watcher) logf(format string, args ...any) {
	if w.Logf != nil {
		w.Logf(format, args...)
	}
}

// span words a length of time to the nearest unit a reader cares about.
func span(length time.Duration) string {
	plural := func(count int, unit string) string {
		if count == 1 {
			return "1 " + unit
		}
		return strconv.Itoa(count) + " " + unit + "s"
	}
	switch {
	case length < hoursFrom:
		return plural(int(length/time.Minute), "minute")
	case length < daysFrom:
		return plural(int(length/time.Hour), "hour")
	default:
		return plural(int(length/day), "day")
	}
}

// Check looks at the archive once and returns what is wrong: the sync
// first, then the mirror, then each probe that does not answer.
func (w Watcher) Check(ctx context.Context) []Problem {
	var problems []Problem
	if problem, found := w.checkSync(); found {
		problems = append(problems, problem)
	}
	if problem, found := w.checkMirror(); found {
		problems = append(problems, problem)
	}
	for _, address := range w.Probes {
		if problem, found := w.checkProbe(ctx, address); found {
			problems = append(problems, problem)
		}
	}
	return problems
}

// checkSync reports a spool whose watermark is older than SyncPatience,
// or cannot be read. A spool that was never synced has nothing to keep
// up with.
func (w Watcher) checkSync() (Problem, bool) {
	mark, synced, err := w.Spool.Watermark()
	if err != nil {
		return Problem{
			Key:   keySync,
			Title: "the state of the sync cannot be read",
			Text:  "The state of the sync cannot be read: " + err.Error() + ".",
		}, true
	}
	if !synced {
		return Problem{}, false
	}
	behind := w.now().Sub(mark)
	if behind <= SyncPatience {
		return Problem{}, false
	}
	return Problem{
		Key:   keySync,
		Title: "the sync is " + span(behind) + " behind",
		Text: fmt.Sprintf("The sync with GitHub is behind. The archive has GitHub's changes up to %s, %s ago, and the sync runs every minute.\n  %s",
			mark.UTC().Format(instantLayout), span(behind), syncHint),
	}, true
}

// checkMirror reports the part whose last push is the oldest, when that
// push is older than MirrorPatience. An archive without marks has no
// mirror to fall behind.
func (w Watcher) checkMirror() (Problem, bool) {
	if w.Marks == "" {
		return Problem{}, false
	}
	entries, err := os.ReadDir(w.Marks)
	if errors.Is(err, fs.ErrNotExist) {
		return Problem{}, false
	}
	if err != nil {
		return Problem{
			Key:   keyMirror,
			Title: "the state of the mirror cannot be read",
			Text:  "The state of the mirror cannot be read: " + err.Error() + ".",
		}, true
	}

	// The oldest push decides.
	var part string
	var pushed time.Time
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if part == "" || info.ModTime().Before(pushed) {
			part = entry.Name()
			pushed = info.ModTime()
		}
	}
	if part == "" {
		return Problem{}, false
	}
	behind := w.now().Sub(pushed)
	if behind <= MirrorPatience {
		return Problem{}, false
	}
	return Problem{
		Key:   keyMirror,
		Title: "the mirror is " + span(behind) + " behind",
		Text: fmt.Sprintf("The mirror is behind. The last push of part %s that succeeded was at %s, %s ago, and a push runs every ten minutes. This machine serves the clones meanwhile.\n  %s",
			part, pushed.UTC().Format(instantLayout), span(behind), mirrorHint),
	}, true
}

// checkProbe reports an address that does not answer 200 in any of
// ProbeAttempts attempts.
func (w Watcher) checkProbe(ctx context.Context, address string) (Problem, bool) {
	pause := w.Pause
	if pause == nil {
		pause = time.Sleep
	}

	var failure string
	for attempt := range ProbeAttempts {
		if attempt > 0 {
			pause(probePause)
		}
		failure = probe(ctx, address)
		if failure == "" {
			return Problem{}, false
		}
	}
	return Problem{
		Key:   keyProbe + address,
		Title: "the site does not answer",
		Text:  fmt.Sprintf("%s does not answer: %s.\n  %s", address, failure, siteHint),
	}, true
}

// probe asks an address once and says what was wrong with the answer, or
// nothing for a 200.
func probe(ctx context.Context, address string) string {
	bounded, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(bounded, http.MethodGet, address, nil)
	if err != nil {
		return err.Error()
	}
	request.Header.Set(clientHeader, loopback)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return err.Error()
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, response.Body)
	if response.StatusCode != http.StatusOK {
		return "the answer is " + response.Status
	}
	return ""
}

// Decide says which mail, if any, the problems of a run call for, given
// what the last run remembered, and returns what this run remembers.
func Decide(previous State, problems []Problem, now time.Time) (Notice, State) {
	next := State{Problems: previous.Problems, Reported: previous.Reported, Troubled: previous.Troubled}

	// A run without a problem ends the trouble the owner was told of,
	// once no run has found a problem for CalmFor. A state written
	// before Troubled existed holds the zero instant, which is long ago.
	if len(problems) == 0 {
		if len(previous.Problems) == 0 || now.Sub(previous.Troubled) < CalmFor {
			return NoNotice, next
		}
		next.Problems = nil
		next.Reported = now
		return Recovered, next
	}
	next.Troubled = now

	// The owner is told of every problem of this run, together with the
	// problems told of before, which may come back.
	told := slices.Clone(previous.Problems)
	unheard := false
	for _, problem := range problems {
		if slices.Contains(told, problem.Key) {
			continue
		}
		told = append(told, problem.Key)
		unheard = true
	}
	slices.Sort(told)
	next.Problems = told

	// A problem the owner has not heard of is mailed at once, and the
	// same problems again after RemindEvery.
	notice := NoNotice
	switch {
	case unheard:
		notice = Alarm
	case now.Sub(previous.Reported) >= RemindEvery:
		notice = Reminder
	}
	if notice != NoNotice {
		next.Reported = now
	}
	return notice, next
}

// compose writes the mail of a notice.
func (w Watcher) compose(notice Notice, problems []Problem) mail {
	message := mail{To: w.To}

	// The subject names the one problem, or counts several.
	what := "all is well again"
	switch {
	case len(problems) == 1:
		what = problems[0].Title
	case len(problems) > 1:
		what = strconv.Itoa(len(problems)) + " problems"
	}
	if notice == Reminder {
		what = "still: " + what
	}
	message.Subject = w.Name + ": " + what

	if notice == Recovered {
		message.Body = "The problems of the last mails have been over for " + span(CalmFor) + ": the sync and the mirror keep up, and the site answers.\n"
		return message
	}
	var texts []string
	for _, problem := range problems {
		texts = append(texts, problem.Text)
	}
	message.Body = strings.Join(texts, "\n\n") + "\n\nThe next mail comes when something else goes wrong, when all has been well for " + span(CalmFor) + ", or in " + span(RemindEvery) + " if nothing changes.\n"
	return message
}

// send posts a mail to the gateway. The gateway says in its answer why it
// refused a mail.
func (w Watcher) send(ctx context.Context, message mail) error {
	encoded, err := json.Marshal(message)
	if err != nil {
		return err
	}
	bounded, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(bounded, http.MethodPost, w.Gateway, bytes.NewReader(encoded))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, answerLimit))
	if err != nil {
		return err
	}

	var answer struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(raw, &answer)
	if answer.Error != "" {
		return fmt.Errorf("the mail gateway refused the mail: %s", answer.Error)
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("the mail gateway answered %s", response.Status)
	}
	return nil
}

// load reads what the last run remembered. A watcher that never ran
// remembers nothing.
func (w Watcher) load() (State, error) {
	raw, err := os.ReadFile(w.State)
	if errors.Is(err, fs.ErrNotExist) {
		return State{}, nil
	}
	if err != nil {
		return State{}, err
	}
	var held State
	if err := json.Unmarshal(raw, &held); err != nil {
		return State{}, fmt.Errorf("read %s: %w", w.State, err)
	}
	return held, nil
}

// save writes what this run remembers, so that a reader sees the old
// content or the new.
func (w Watcher) save(held State) error {
	raw, err := json.MarshalIndent(held, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(filepath.Dir(w.State), filepath.Base(w.State)+".tmp")
	if err := os.WriteFile(tmp, append(raw, '\n'), stateMode); err != nil {
		return err
	}
	return os.Rename(tmp, w.State)
}

// Run looks at the archive once and mails what changed. A mail that
// could not be sent is not remembered as sent, so the next run sends it.
func (w Watcher) Run(ctx context.Context) error {
	problems := w.Check(ctx)
	for _, problem := range problems {
		w.logf("%s", problem.Title)
	}

	previous, err := w.load()
	if err != nil {
		return err
	}
	notice, next := Decide(previous, problems, w.now())
	if notice != NoNotice {
		message := w.compose(notice, problems)
		if err := w.send(ctx, message); err != nil {
			return err
		}
		w.logf("mailed %q", message.Subject)
	}
	return w.save(next)
}
