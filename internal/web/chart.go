package web

import (
	"math"
	"strconv"
	"strings"
)

// The geometry of a column chart, in the units of its SVG view box. The
// page scales the drawing to the width it has.
const (
	chartWidth  = 1000.0
	chartHeight = 260.0

	// chartLeft holds the labels of the value axis, chartTop the label
	// over the tallest column, and chartBottom the labels under the
	// columns.
	chartLeft   = 52.0
	chartRight  = 8.0
	chartTop    = 22.0
	chartBottom = 26.0

	// maxColumnWidth caps a column, so that a chart of a few columns
	// keeps thin marks with air between them.
	maxColumnWidth = 24.0

	// columnGap is the empty space between two columns, and segmentGap
	// between two segments of one column.
	columnGap  = 2.0
	segmentGap = 2.0

	// columnRadius rounds the top of a column, the end that shows the
	// value. The foot on the baseline stays square.
	columnRadius = 4.0

	// maxAxisSteps is the most steps the value axis takes to pass the
	// largest value.
	maxAxisSteps = 4

	// minAxisStep is the smallest step of the value axis. The charts
	// count threads, percent and whole units of time, so a step under
	// one would label lines that no value can sit on.
	minAxisStep = 1.0

	// compactFrom is the value from which the labels of an axis are
	// written as thousands, and millionFrom as millions.
	compactFrom = 10_000
	millionFrom = 1_000_000

	// capOffset lifts the label of a column off the column's top, and
	// tickOffset moves the labels of the value axis off the plot.
	capOffset  = 6.0
	tickOffset = 8.0

	// labelOffset drops the labels under the columns below the baseline.
	labelOffset = 17.0
)

// columnInput is one column of a chart as the data gives it.
type columnInput struct {
	// Values are the amounts of the series, the lowest segment first.
	Values []float64

	// Title is what a pointer held over the column shows.
	Title string

	// Label is written under the column, and Cap over it. Either may
	// be empty.
	Label string
	Cap   string

	// URL, when set, makes the column a link.
	URL string
}

// chartSegment is one drawn segment of a column.
type chartSegment struct {
	// Series is the position of the segment's series, from 1, which
	// picks the color.
	Series int

	Y      float64
	Height float64

	// Path draws the segment, with a rounded top on the segment that
	// ends the column.
	Path string
}

// chartColumn is one drawn column.
type chartColumn struct {
	columnInput

	X      float64
	Width  float64
	Center float64

	// SlotX and SlotWidth span everything the column may be pointed
	// at by: its share of the plot's width, at the plot's full height.
	SlotX     float64
	SlotWidth float64

	// CapY is where the label over the column sits.
	CapY float64

	Segments []chartSegment
}

// chartTick is one labeled line of the value axis.
type chartTick struct {
	Value float64
	Label string
	Y     float64
}

// columnChart is a column chart ready to draw.
type columnChart struct {
	Width  float64
	Height float64

	// Left and Right are the ends of the plot, Top its upper edge and
	// Baseline the line the columns stand on.
	Left     float64
	Right    float64
	Top      float64
	Baseline float64

	// TickX is where the labels of the value axis end, and LabelY
	// where the labels under the columns sit.
	TickX  float64
	LabelY float64

	Ticks   []chartTick
	Columns []chartColumn
}

// round keeps two decimals of a coordinate, which is all a drawing needs.
func round(value float64) float64 {
	return math.Round(value*100) / 100
}

// coordinate writes a coordinate for an SVG path.
func coordinate(value float64) string {
	return strconv.FormatFloat(round(value), 'f', -1, 64)
}

// axisLabel writes the value of a tick: in full under compactFrom, and as
// thousands or millions on an axis that reaches further.
func axisLabel(value, top float64) string {
	switch {
	case top >= millionFrom:
		return strconv.FormatFloat(value/millionFrom, 'f', -1, 64) + "M"
	case top >= compactFrom && value != 0:
		return strconv.FormatFloat(value/1000, 'f', -1, 64) + "K"
	case value == math.Trunc(value):
		return count(int(value))
	}
	return strconv.FormatFloat(value, 'f', -1, 64)
}

// axisTicks returns the ticks of a value axis that starts at zero and
// reaches the largest value: round numbers, a few steps apart. The Y of
// each tick is left for the chart to set.
func axisTicks(largest float64) []chartTick {
	if largest <= 0 {
		largest = 1
	}

	// The step is the smallest of 1, 2 and 5 times a power of ten that
	// passes the largest value in few enough steps.
	step := math.Pow(10, math.Floor(math.Log10(largest))-1)
	for _, factor := range []float64{1, 2, 5, 10, 20, 50, 100} {
		candidate := step * factor
		if candidate < minAxisStep {
			continue
		}
		if math.Ceil(largest/candidate) <= maxAxisSteps {
			step = candidate
			break
		}
	}
	steps := int(math.Ceil(largest / step))
	top := float64(steps) * step

	ticks := make([]chartTick, 0, steps+1)
	for index := 0; index <= steps; index++ {
		value := float64(index) * step
		ticks = append(ticks, chartTick{Value: value, Label: axisLabel(value, top)})
	}
	return ticks
}

// segmentPath draws one segment of a column: a rectangle, with its two
// upper corners rounded when the segment ends the column.
func segmentPath(x, y, width, height, radius float64) string {
	radius = math.Min(radius, math.Min(width/2, height))
	right, bottom := x+width, y+height
	var path strings.Builder
	path.WriteString("M" + coordinate(x) + "," + coordinate(bottom))
	path.WriteString("V" + coordinate(y+radius))
	path.WriteString("Q" + coordinate(x) + "," + coordinate(y) + " " + coordinate(x+radius) + "," + coordinate(y))
	path.WriteString("H" + coordinate(right-radius))
	path.WriteString("Q" + coordinate(right) + "," + coordinate(y) + " " + coordinate(right) + "," + coordinate(y+radius))
	path.WriteString("V" + coordinate(bottom) + "Z")
	return path.String()
}

// newColumnChart lays out a column chart. The columns share the width of
// the plot, each stands on the baseline, and the value axis runs from
// zero to a round number at or over the tallest column.
func newColumnChart(inputs []columnInput) columnChart {
	chart := columnChart{
		Width:    chartWidth,
		Height:   chartHeight,
		Left:     chartLeft,
		Right:    chartWidth - chartRight,
		Top:      chartTop,
		Baseline: chartHeight - chartBottom,
		TickX:    chartLeft - tickOffset,
	}
	chart.LabelY = chart.Baseline + labelOffset

	// The axis reaches the tallest column.
	largest := 0.0
	for _, input := range inputs {
		total := 0.0
		for _, value := range input.Values {
			total += value
		}
		largest = math.Max(largest, total)
	}
	chart.Ticks = axisTicks(largest)
	top := chart.Ticks[len(chart.Ticks)-1].Value
	plotHeight := chart.Baseline - chart.Top
	for index := range chart.Ticks {
		chart.Ticks[index].Y = round(chart.Baseline - chart.Ticks[index].Value/top*plotHeight)
	}
	if len(inputs) == 0 {
		return chart
	}

	// Each column sits in the middle of its share of the width.
	slot := (chart.Right - chart.Left) / float64(len(inputs))
	width := math.Max(1, math.Min(maxColumnWidth, slot-columnGap))
	for position, input := range inputs {
		column := chartColumn{columnInput: input, Width: round(width)}
		column.SlotX = round(chart.Left + float64(position)*slot)
		column.SlotWidth = round(slot)
		column.X = round(column.SlotX + (slot-width)/2)
		column.Center = round(column.SlotX + slot/2)

		// The segments stack from the baseline up, with a gap between
		// two of them.
		last := -1
		for series, value := range input.Values {
			if value > 0 {
				last = series
			}
		}
		floor := chart.Baseline
		for series, value := range input.Values {
			if value <= 0 {
				continue
			}
			height := value / top * plotHeight
			y := floor - height
			drawn := height
			if floor < chart.Baseline && drawn > segmentGap {
				drawn -= segmentGap
			}
			radius := 0.0
			if series == last {
				radius = columnRadius
			}
			column.Segments = append(column.Segments, chartSegment{
				Series: series + 1,
				Y:      round(y),
				Height: round(drawn),
				Path:   segmentPath(column.X, y, width, drawn, radius),
			})
			floor = y
		}
		column.CapY = round(floor - capOffset)
		chart.Columns = append(chart.Columns, column)
	}
	return chart
}

// markView is one column as the template draws it: the column, and the
// measures of its chart that the column's marks need.
type markView struct {
	chartColumn
	Top        float64
	PlotHeight float64
	LabelY     float64
}
