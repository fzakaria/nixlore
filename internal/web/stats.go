package web

import (
	"math"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/fzakaria/nixlore/internal/catalog"
	"github.com/fzakaria/nixlore/internal/thread"
)

const (
	// statsPath is the address of the statistics page.
	statsPath = "/stats"

	// updateBot is the account that opens the automatic version updates
	// of nixpkgs.
	updateBot = "r-ryantm"

	// minYearSample is the fewest pull requests of a year that the
	// charts by year draw a value from. A median or a share of fewer
	// says more about which threads the archive happens to hold than
	// about the year.
	minYearSample = 30

	// monthsInYear is the number of cells in a year's row of months.
	monthsInYear = 12

	// monthTitleLayout is how the title of a month's column names the
	// month.
	monthTitleLayout = "January 2006"

	// The spans from which a duration is written in a larger unit, and
	// the number from which a duration is written without a decimal.
	hoursFrom    = time.Hour
	daysFrom     = 48 * time.Hour
	wholeFrom    = 10.0
	percentWhole = 100.0
)

// monthCell is one month of a year: how many threads were opened in the
// month, and the listing of them.
type monthCell struct {
	Pulls  int
	Issues int
	URL    string
}

// Count is the number of threads opened in the month.
func (m monthCell) Count() int {
	return m.Pulls + m.Issues
}

// yearRow sums up the threads opened in one year.
type yearRow struct {
	Year   int
	Pulls  int
	Issues int

	// Merged counts the pull requests of the year that were merged, and
	// Bot the ones the update bot opened.
	Merged int
	Bot    int

	// MergeMedian is the median time from opening to merge of the merged
	// pull requests whose merge instant the catalog holds. Timed counts
	// those.
	MergeMedian time.Duration
	Timed       int

	Months [monthsInYear]monthCell
}

// MergedShare is the share of the year's pull requests that were merged,
// in percent.
func (y yearRow) MergedShare() float64 {
	return share(y.Merged, y.Pulls)
}

// BotShare is the share of the year's pull requests that the update bot
// opened, in percent.
func (y yearRow) BotShare() float64 {
	return share(y.Bot, y.Pulls)
}

// share returns a part of a whole in percent, and zero of an empty whole.
func share(part, whole int) float64 {
	if whole == 0 {
		return 0
	}
	return percentWhole * float64(part) / float64(whole)
}

// summary is what the statistics page knows about a catalog.
type summary struct {
	Threads int
	Pulls   int
	Issues  int
	Open    int

	// Lowest and Highest are the ends of the range of thread numbers.
	Lowest  int
	Highest int

	// Years holds a row per year in which a thread was opened, the
	// earliest first, with no year left out in between.
	Years []yearRow
}

// median returns the middle of some durations, or zero of none. The
// slice is sorted in place.
func median(spans []time.Duration) time.Duration {
	if len(spans) == 0 {
		return 0
	}
	slices.Sort(spans)
	middle := len(spans) / 2
	if len(spans)%2 == 1 {
		return spans[middle]
	}
	return (spans[middle-1] + spans[middle]) / 2
}

// decimal writes a number with one decimal while the number is small, and
// without a decimal that is zero.
func decimal(value float64) string {
	if value >= wholeFrom {
		return strconv.Itoa(int(value + 0.5))
	}
	return strconv.FormatFloat(value, 'f', -1, 64)
}

// spanText writes a duration for a reader: in minutes under an hour, in
// hours under two days, and in days from there.
func spanText(span time.Duration) string {
	switch {
	case span < hoursFrom:
		return strconv.Itoa(int(span.Minutes()+0.5)) + " min"
	case span < daysFrom:
		return decimal(roundTenth(span.Hours())) + " h"
	}
	return decimal(roundTenth(span.Hours()/day.Hours())) + " d"
}

// roundTenth keeps one decimal of a number.
func roundTenth(value float64) float64 {
	return float64(int(value*10+0.5)) / 10
}

// count writes a whole number with commas between its thousands.
func count(number int) string {
	digits := strconv.Itoa(number)
	const group = 3
	if number < 0 || len(digits) <= group {
		return digits
	}
	head := len(digits) % group
	if head == 0 {
		head = group
	}
	text := digits[:head]
	for start := head; start < len(digits); start += group {
		text += "," + digits[start:start+group]
	}
	return text
}

// plural writes a count with its noun, in the singular for one.
func plural(number int, noun string) string {
	if number == 1 {
		return "1 " + noun
	}
	return count(number) + " " + noun + "s"
}

// summarize counts a catalog by the year and the month each thread was
// opened in.
func summarize(loaded *catalog.Catalog) *summary {
	summed := &summary{}
	years := map[int]*yearRow{}
	spans := map[int][]time.Duration{}

	for entry := range loaded.All() {
		// The totals and the range of numbers.
		summed.Threads++
		if entry.State == thread.StateOpen {
			summed.Open++
		}
		if summed.Lowest == 0 || entry.Number < summed.Lowest {
			summed.Lowest = entry.Number
		}
		summed.Highest = max(summed.Highest, entry.Number)

		// The year and the month of the thread.
		opened := entry.CreatedAt.UTC()
		row, ok := years[opened.Year()]
		if !ok {
			row = &yearRow{Year: opened.Year()}
			years[opened.Year()] = row
		}
		cell := &row.Months[opened.Month()-1]
		if entry.Kind != thread.KindPullRequest {
			summed.Issues++
			row.Issues++
			cell.Issues++
			continue
		}
		summed.Pulls++
		row.Pulls++
		cell.Pulls++

		// What became of the pull request.
		if entry.Author == updateBot {
			row.Bot++
		}
		if entry.State != thread.StateMerged {
			continue
		}
		row.Merged++
		if entry.ClosedAt.After(entry.CreatedAt) {
			spans[row.Year] = append(spans[row.Year], entry.ClosedAt.Sub(entry.CreatedAt))
		}
	}
	if len(years) == 0 {
		return summed
	}

	// A year without a thread between two years with threads keeps its
	// place, so the charts do not close the gap.
	first, last := math.MaxInt, 0
	for year := range years {
		first, last = min(first, year), max(last, year)
	}
	for year := first; year <= last; year++ {
		row, ok := years[year]
		if !ok {
			row = &yearRow{Year: year}
		}
		row.Timed = len(spans[year])
		row.MergeMedian = median(spans[year])
		for month := range row.Months {
			query := listingQuery{Base: homePath, Month: time.Date(year, time.Month(month+1), 1, 0, 0, 0, 0, time.UTC).Format(monthLayout)}
			row.Months[month].URL = query.url()
		}
		summed.Years = append(summed.Years, *row)
	}
	return summed
}

// tile is one headline number of the statistics page.
type tile struct {
	Label string
	Value string
}

// statsPage is the data of the statistics page.
type statsPage struct {
	site
	Summary *summary
	Tiles   []tile

	// Opened charts the threads opened in each month, MergeTime the
	// median time to merge by year and BotShare the update bot's share
	// of pull requests by year.
	Opened    columnChart
	MergeTime columnChart
	BotShare  columnChart

	// MergeUnit names the unit of the MergeTime chart's axis.
	MergeUnit string

	// Bot is the account the BotShare chart is about.
	Bot string

	// MinSample is the fewest pull requests of a year that the charts
	// by year draw a value from.
	MinSample int

	// Years are the rows of the table, the latest year first, and
	// MonthNames the heads of its month columns.
	Years      []yearRow
	MonthNames []string
}

// stats serves the statistics page: what the archive holds, counted by
// year and month. The page counts threads and never ranks people.
func (s *Server) stats(writer http.ResponseWriter, request *http.Request) {
	loaded, err := s.catalog()
	if err != nil {
		http.Error(writer, "the catalog could not be read: "+err.Error(), http.StatusInternalServerError)
		return
	}
	summed := s.summary(loaded)
	data := statsPage{site: s.site(""), Summary: summed, Bot: updateBot, MinSample: minYearSample}
	data.Tiles = []tile{
		{"threads", count(summed.Threads)},
		{"pull requests", count(summed.Pulls)},
		{"issues", count(summed.Issues)},
		{"open now", count(summed.Open)},
	}
	for month := time.January; month <= time.December; month++ {
		data.MonthNames = append(data.MonthNames, month.String()[:3])
	}
	data.Years = slices.Clone(summed.Years)
	slices.Reverse(data.Years)

	// The months, from the first with a thread to the last, each a
	// column of pull requests under issues.
	var months []columnInput
	for _, row := range summed.Years {
		for index, cell := range row.Months {
			month := time.Date(row.Year, time.Month(index+1), 1, 0, 0, 0, 0, time.UTC)
			input := columnInput{
				Values: []float64{float64(cell.Pulls), float64(cell.Issues)},
				Title:  month.Format(monthTitleLayout) + ": " + plural(cell.Pulls, "pull request") + ", " + plural(cell.Issues, "issue"),
				URL:    cell.URL,
			}
			if month.Month() == time.January {
				input.Label = strconv.Itoa(row.Year)
			}
			months = append(months, input)
		}
	}
	months = trimEmpty(months)
	if len(months) > 0 && !slices.ContainsFunc(months, func(input columnInput) bool { return input.Label != "" }) {
		months[0].Label = strconv.Itoa(summed.Years[0].Year)
	}
	data.Opened = newColumnChart(months)

	// The unit of the merge times is the one the longest median reads
	// best in.
	longest := time.Duration(0)
	for _, row := range summed.Years {
		if row.Timed >= minYearSample {
			longest = max(longest, row.MergeMedian)
		}
	}
	unit, name := time.Minute, "minutes"
	switch {
	case longest >= daysFrom:
		unit, name = day, "days"
	case longest >= hoursFrom:
		unit, name = time.Hour, "hours"
	}
	data.MergeUnit = name

	merges, bots := yearColumns(summed.Years, unit)
	data.MergeTime = newColumnChart(merges)
	data.BotShare = newColumnChart(bots)
	s.render(writer, http.StatusOK, pageStats, data)
}

// yearColumns returns the columns of the two charts by year: the median
// time to merge, in the given unit, and the update bot's share of pull
// requests. A year with fewer pull requests than minYearSample says
// nothing about the year, so the year gets no column at either end of a
// chart and an empty column between two years that have enough, which
// keeps the years evenly spaced.
func yearColumns(years []yearRow, unit time.Duration) (merges, bots []columnInput) {
	var mergesKnown, botsKnown []bool
	for _, row := range years {
		year := strconv.Itoa(row.Year)
		thin := columnInput{Values: []float64{0}, Title: year + ": too few pull requests in the archive to say", Label: year}

		// The median time to merge of the year.
		merge := thin
		if row.Timed >= minYearSample {
			merge.Values = []float64{float64(row.MergeMedian) / float64(unit)}
			merge.Title = year + ": half of " + plural(row.Timed, "merged pull request") + " took under " + spanText(row.MergeMedian)
			merge.Cap = spanText(row.MergeMedian)
		}
		merges = append(merges, merge)
		mergesKnown = append(mergesKnown, row.Timed >= minYearSample)

		// The update bot's share of the year.
		bot := thin
		if row.Pulls >= minYearSample {
			bot.Values = []float64{row.BotShare()}
			bot.Title = year + ": " + count(row.Bot) + " of " + plural(row.Pulls, "pull request")
			bot.Cap = decimal(roundTenth(row.BotShare())) + "%"
		}
		bots = append(bots, bot)
		botsKnown = append(botsKnown, row.Pulls >= minYearSample)
	}
	return trimUnknown(merges, mergesKnown), trimUnknown(bots, botsKnown)
}

// trimUnknown drops the columns that are not known from both ends of a
// chart. known says of each column whether the column has a value to
// draw.
func trimUnknown(columns []columnInput, known []bool) []columnInput {
	first, last := slices.Index(known, true), len(known)-1
	if first < 0 {
		return nil
	}
	for !known[last] {
		last--
	}
	return columns[first : last+1]
}

// trimEmpty drops the columns without a value from both ends of a chart,
// so a chart starts and ends at a month that has a thread.
func trimEmpty(columns []columnInput) []columnInput {
	empty := func(column columnInput) bool {
		for _, value := range column.Values {
			if value > 0 {
				return false
			}
		}
		return true
	}
	for len(columns) > 0 && empty(columns[0]) {
		columns = columns[1:]
	}
	for len(columns) > 0 && empty(columns[len(columns)-1]) {
		columns = columns[:len(columns)-1]
	}
	return columns
}

// summary returns the summary of a catalog, counted once for each load of
// the catalog.
func (s *Server) summary(loaded *catalog.Catalog) *summary {
	s.summaryMutex.Lock()
	defer s.summaryMutex.Unlock()
	if s.summaryOf != loaded {
		s.summaryOf, s.summaryHeld = loaded, summarize(loaded)
	}
	return s.summaryHeld
}
