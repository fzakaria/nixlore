package web

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestMedian checks the median of durations: the middle one of an odd
// count, the mean of the middle two of an even count, and zero for none.
// The durations are given out of order.
func TestMedian(t *testing.T) {
	hours := func(counts ...int) []time.Duration {
		spans := make([]time.Duration, 0, len(counts))
		for _, count := range counts {
			spans = append(spans, time.Duration(count)*time.Hour)
		}
		return spans
	}
	cases := []struct {
		spans []time.Duration
		want  time.Duration
	}{
		{hours(9, 1, 5), 5 * time.Hour},
		{hours(8, 2, 4, 6), 5 * time.Hour},
		{nil, 0},
	}
	for _, test := range cases {
		if got := median(test.spans); got != test.want {
			t.Errorf("median(%v) = %v, want %v", test.spans, got, test.want)
		}
	}
}

// TestSpan checks how a duration is written for a reader: in minutes
// under an hour, in hours under two days, and in days from there, with
// one decimal while the number is small.
func TestSpan(t *testing.T) {
	cases := map[time.Duration]string{
		20 * time.Minute:    "20 min",
		90 * time.Minute:    "1.5 h",
		30 * time.Hour:      "30 h",
		60 * time.Hour:      "2.5 d",
		30 * 24 * time.Hour: "30 d",
	}
	for span, want := range cases {
		if got := spanText(span); got != want {
			t.Errorf("spanText(%v) = %q, want %q", span, got, want)
		}
	}
}

// TestAxisTicks checks that the ticks of a value axis are round numbers
// that reach the largest value in a few steps, written in full under ten
// thousand and compactly from there.
func TestAxisTicks(t *testing.T) {
	cases := []struct {
		largest float64
		want    []string
	}{
		{7, []string{"0", "2", "4", "6", "8"}},
		{950, []string{"0", "500", "1,000"}},
		{23000, []string{"0", "10K", "20K", "30K"}},
		{0, []string{"0", "1"}},
	}
	for _, test := range cases {
		var got []string
		for _, tick := range axisTicks(test.largest) {
			got = append(got, tick.Label)
		}
		if strings.Join(got, " ") != strings.Join(test.want, " ") {
			t.Errorf("axisTicks(%v) = %v, want %v", test.largest, got, test.want)
		}
	}
}

// TestColumnChart checks the geometry of a column chart: the tallest
// column reaches the top tick or stays under it, every column stands on
// the baseline, a column is never wider than the cap, and the segments of
// a stack do not overlap. The chart has three columns of two segments.
func TestColumnChart(t *testing.T) {
	drawn := newColumnChart([]columnInput{
		{Values: []float64{10, 5}, Title: "first"},
		{Values: []float64{40, 10}, Title: "second"},
		{Values: []float64{0, 0}, Title: "third"},
	})
	if len(drawn.Columns) != 3 {
		t.Fatalf("%d columns", len(drawn.Columns))
	}
	for _, column := range drawn.Columns {
		if column.Width > maxColumnWidth {
			t.Errorf("%s is %v wide, over the cap", column.Title, column.Width)
		}
		lowest := drawn.Baseline
		for _, segment := range column.Segments {
			if segment.Y+segment.Height > lowest+0.01 {
				t.Errorf("%s: a segment ends at %v, below %v", column.Title, segment.Y+segment.Height, lowest)
			}
			if segment.Y < chartTop-0.01 {
				t.Errorf("%s: a segment starts above the plot", column.Title)
			}
			lowest = segment.Y
		}
	}
	if len(drawn.Columns[2].Segments) != 0 {
		t.Error("a column of zeros drew a segment")
	}
}

// TestStatsPage checks the statistics page against the two fixtures: one
// pull request, merged twenty minutes after it was opened, and one open
// issue, both of December 2026. The page counts them, gives the year its
// row with the median time to merge, links the month to its listing, and
// draws a chart with a title for the month.
func TestStatsPage(t *testing.T) {
	handler, _ := newSite(t, inboxImported)
	status, _, body := get(t, handler, "/stats")
	if status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
	mustContain(t, body,
		`<a class="brand" href="/">`,
		"<svg",
		"<title>December 2026: 1 pull request, 1 issue</title>",
		`href="/?month=2026-12"`,
		`<th scope="row">2026</th>`,
		"20 min",
		`<a href="/stats">statistics</a>`,
	)

	// Both fixtures are of 2026, so the tables have that one year.
	if rows := strings.Count(body, `<th scope="row">`); rows != 2 {
		t.Errorf("the two tables have %d rows of years, want one each", rows)
	}
}
