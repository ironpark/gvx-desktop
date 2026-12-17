package ui

import (
	"fmt"
	"time"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/ui/chart"
	"github.com/ironpark/ggui/widget"
)

// What a chart of the usage history draws.
const (
	MetricCPU     = "cpu"
	MetricMemory  = "memory"
	MetricNetwork = "network"
)

// metricTitle names a metric.
func metricTitle(metric string) string {
	switch metric {
	case MetricMemory:
		return tr("Memory")
	case MetricNetwork:
		return tr("Network")
	}
	return tr("CPU")
}

// byteScale is the unit a chart of bytes is drawn in, by the most it
// shows: the divisor and the unit's name.
func byteScale(most float64) (div float64, unit string) {
	div, unit = 1, "B"
	for _, u := range []string{"KiB", "MiB", "GiB", "TiB"} {
		if most < div*1024 {
			break
		}
		div, unit = div*1024, u
	}
	return div, unit
}

// chartSeries is what a chart of points draws: its lines, the points as
// the chart takes them, and the unit its figures are in.
type chartSeries struct {
	Config chart.Config
	Data   []chart.Datum
	Unit   string
}

// usageSeries makes the last span of points into a chart of metric. A span
// of 0 is all of them.
func usageSeries(points []UsagePoint, metric string, span time.Duration) chartSeries {
	if span > 0 && len(points) > 0 {
		from := points[len(points)-1].At.Add(-span)
		for len(points) > 0 && points[0].At.Before(from) {
			points = points[1:]
		}
	}
	var s chartSeries
	label := func(p UsagePoint) string { return p.At.Format("15:04:05") }
	switch metric {
	case MetricNetwork:
		most := 0.0
		for _, p := range points {
			most = max(most, p.Rx, p.Tx)
		}
		div, unit := byteScale(most)
		s.Unit = unit + "/s"
		s.Config = chart.Config{
			{Key: "rx", Label: tr("Received"), ColorIndex: 1},
			{Key: "tx", Label: tr("Sent"), UseColorIndex: true}, // the first of the theme's chart colors
		}
		for _, p := range points {
			s.Data = append(s.Data, chart.Datum{Label: label(p), Values: map[string]float64{"rx": p.Rx / div, "tx": p.Tx / div}})
		}
	case MetricMemory:
		most := 0.0
		for _, p := range points {
			most = max(most, float64(p.Memory))
		}
		div, unit := byteScale(most)
		s.Unit = unit
		s.Config = chart.Config{{Key: "v", Label: tr("Memory"), ColorIndex: 2}}
		for _, p := range points {
			s.Data = append(s.Data, chart.Datum{Label: label(p), Values: map[string]float64{"v": float64(p.Memory) / div}})
		}
	default:
		s.Unit = "%"
		s.Config = chart.Config{{Key: "v", Label: tr("CPU"), UseColorIndex: true}}
		for _, p := range points {
			s.Data = append(s.Data, chart.Datum{Label: label(p), Values: map[string]float64{"v": p.CPU}})
		}
	}
	return s
}

// The ways a chart of the usage history is drawn.
const (
	ChartArea = "area"
	ChartLine = "line"
	ChartBar  = "bar"
)

// usageChart is a chart of one series of the usage history, drawn again
// as the history grows: metric of the series kept under key, over the last
// span, drawn as style, so high. While there are too few points to draw,
// it says so.
func usageChart(m *Model, key, metric, style string, span time.Duration, height float64) ggui.Widget {
	series := ggui.Map(m.UsageHistory, func(h UsageHistory) chartSeries {
		return usageSeries(h[key], metric, span)
	}).WithEqual(nil)
	return ggui.View(series, func(s chartSeries) ggui.Widget {
		if len(s.Data) < 2 {
			return widget.Box(widget.Center(widget.Text(tr("Collecting samples…")).Size(12).Color(colorDim))).Height(height)
		}
		var c *chart.CartesianChartWidget
		switch style {
		case ChartLine:
			c = chart.Line(s.Data, s.Config).Curve(chart.CurveMonotone).Dots(false).StrokeWidth(1.5)
		case ChartBar:
			c = chart.Bar(s.Data, s.Config)
		default:
			c = chart.Area(s.Data, s.Config).Curve(chart.CurveMonotone).Dots(false)
		}
		unit := s.Unit
		c = c.Height(height).Axes(false, true).Grid(true).Legend(len(s.Config) > 1).
			Animation(0).AnimationDelay(0).
			Tooltip(chart.TooltipOptions{FormatValue: func(v float64, _ chart.Series, _ chart.Datum) string {
				return chartFigure(v) + " " + unit
			}}).
			Name(metricTitle(metric) + " · " + unit)
		return c
	})
}

// chartFigure is a chart's figure in a few digits.
func chartFigure(v float64) string {
	if v < 9.95 {
		return fmt.Sprintf("%.1f", v)
	}
	return fmt.Sprintf("%.0f", v)
}

// usageNow is the last point of a series of the usage history.
func usageNow(m *Model, key string) ggui.Readable[UsagePoint] {
	return ggui.Map(m.UsageHistory, func(h UsageHistory) UsagePoint {
		if p := h[key]; len(p) > 0 {
			return p[len(p)-1]
		}
		return UsagePoint{}
	})
}
