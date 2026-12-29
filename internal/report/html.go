package report

import (
	"bytes"
	_ "embed"
	"fmt"
	"html/template"
	"io"
	"math"

	"github.com/Hellblazer704/gogc-whatif/internal/units"
)

//go:embed page.html
var pageSource string

var page = template.Must(template.New("page").Parse(pageSource))

const (
	chartW, chartH               = 720.0, 400.0
	padLeft, padRight            = 64.0, 40.0
	padTop, padBottom            = 24.0, 48.0
	axisTicks                    = 5
	labelGap                     = 18.0
	plotW, plotH                 = chartW - padLeft - padRight, chartH - padTop - padBottom
	plotRight, plotBottom        = chartW - padRight, chartH - padBottom
	hitRadius             int    = 16
	unlimited             string = "off"
)

type tick struct {
	Pos   float64
	Label string
}

type dot struct {
	X, Y       float64
	Label, Tip string
	ShowLabel  bool
	Now        bool
}

type chart struct {
	*Prediction
	XTitle         string
	XTicks, YTicks []tick
	Line           string
	Dots           []dot
	Table          []tableRow
	W, H, L, R, T  float64
	B              float64
	Hit            int
}

type tableRow struct {
	GOGC, Limit, CPU, Share, Collections, Heap, RSS string
	Now                                             bool
}

// HTML writes a self-contained page: GC CPU against memory, one dot for each
// setting, and the same numbers as a table.
func (p *Prediction) HTML(w io.Writer) error {
	c := chart{Prediction: p, XTitle: "Predicted peak RSS", W: chartW, H: chartH, L: padLeft, R: plotRight, T: padTop, B: plotBottom, Hit: hitRadius}
	mem := func(r Row) float64 { return r.PeakRSS }
	if p.Recorded.PeakRSS == 0 {
		c.XTitle = "Predicted peak heap"
		mem = func(r Row) float64 { return r.PeakHeap }
	}
	var maxX, maxY float64
	for _, r := range p.Rows {
		if !r.Thrashing {
			maxX, maxY = max(maxX, mem(r)), max(maxY, r.GCCPU)
		}
	}
	const mib = 1 << 20
	stepX, stepY := niceStep(maxX/mib)*mib, niceStep(maxY)
	topX, topY := stepX*math.Ceil(maxX/stepX), stepY*math.Ceil(maxY/stepY)
	x := func(v float64) float64 { return padLeft + plotW*v/topX }
	y := func(v float64) float64 { return plotBottom - plotH*v/topY }
	for v := 0.0; v <= topX*1.001; v += stepX {
		c.XTicks = append(c.XTicks, tick{x(v), fmt.Sprintf("%.0f MiB", v/mib)})
	}
	for v := 0.0; v <= topY*1.001; v += stepY {
		c.YTicks = append(c.YTicks, tick{y(v), fmt.Sprintf("%.3gs", v)})
	}

	for _, r := range p.Rows {
		now := r.GOGC == p.Recorded.GOGC && r.Limit == p.Recorded.Limit
		cpu := seconds(r.GCCPU)
		if r.Thrashing {
			cpu = "thrashing"
		}
		row := tableRow{GOGC: r.GOGC, Limit: r.Limit, CPU: cpu, Collections: count(r.Collections), Heap: units.Bytes(r.PeakHeap), Now: now}
		if p.CPU > 0 && !r.Thrashing {
			row.Share = fmt.Sprintf("%.1f%%", r.GCShare)
		}
		if r.PeakRSS > 0 {
			row.RSS = units.Bytes(r.PeakRSS)
		}
		if r.Thrashing {
			row.Collections, row.Heap, row.RSS = "-", "-", "over limit"
		}
		c.Table = append(c.Table, row)
		if r.Thrashing {
			continue
		}
		name := r.GOGC
		if r.Limit != unlimited {
			name += " / " + r.Limit
		}
		d := dot{X: x(mem(r)), Y: y(r.GCCPU), Label: name, Now: now, ShowLabel: true}
		d.Tip = fmt.Sprintf("GOGC=%s, GOMEMLIMIT=%s: %s of GC CPU, %s, %s collections", r.GOGC, r.Limit, cpu, units.Bytes(mem(r)), count(r.Collections))
		for _, o := range c.Dots {
			if o.ShowLabel && math.Abs(o.X-d.X) < labelGap*1.6 && math.Abs(o.Y-d.Y) < labelGap {
				d.ShowLabel = false // the tooltip and the table still have it
			}
		}
		if r.Limit == unlimited {
			cmd := "L"
			if c.Line == "" {
				cmd = "M"
			}
			c.Line += fmt.Sprintf("%s%.1f %.1f", cmd, d.X, d.Y)
		}
		c.Dots = append(c.Dots, d)
	}
	var b bytes.Buffer
	if err := page.Execute(&b, c); err != nil {
		return err
	}
	_, err := w.Write(b.Bytes())
	return err
}

// niceStep picks a round distance between axis ticks.
func niceStep(top float64) float64 {
	if top <= 0 {
		return 1
	}
	raw := top / axisTicks
	unit := math.Pow(10, math.Floor(math.Log10(raw)))
	for _, m := range []float64{1, 2, 2.5, 5} {
		if raw <= m*unit {
			return m * unit
		}
	}
	return 10 * unit
}
