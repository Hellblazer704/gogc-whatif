package report

import (
	"fmt"
	"io"
	"math"
	"strings"
	"text/tabwriter"

	"github.com/Hellblazer704/gogc-whatif/internal/model"
	"github.com/Hellblazer704/gogc-whatif/internal/trace"
	"github.com/Hellblazer704/gogc-whatif/internal/units"
)

// Check compares one measured run with its prediction and with the rule of
// thumb from the Go GC guide.
type Check struct {
	Measured  Row  `json:"measured"`
	Predicted Row  `json:"predicted"`
	Simple    *Row `json:"rule_of_thumb,omitempty"` // absent with a memory limit
}

// Errors summarises relative errors, as fractions of the measured value.
type Errors struct {
	Mean  float64 `json:"mean"`
	Worst float64 `json:"worst"`
}

// Comparison is the answer of validate and compare.
type Comparison struct {
	Recorded Row               `json:"recorded"`
	Checks   []Check           `json:"checks"`
	Errors   map[string]Errors `json:"errors"`
	Notes    []string          `json:"notes,omitempty"`
}

// NewComparison starts a comparison against one recording.
func NewComparison(m *model.Model, rec *trace.Recording) *Comparison {
	return &Comparison{Recorded: newRow(m.Recorded(), 0, 0), Notes: rec.Notes}
}

// Add checks the prediction for the setting other was run with.
func (c *Comparison) Add(m *model.Model, other *trace.Recording) error {
	got, err := model.Measure(other)
	if err != nil {
		return err
	}
	if !m.Cold() && other.Meta != nil {
		// Windows of two runs never have quite the same length.
		if w := got.Window; w > 0 {
			f := m.Window() / w
			got.Cycles, got.GCCPU = got.Cycles*f, model.Scale(got.GCCPU, f)
		}
	}
	set := model.Setting{GOGC: other.GOGC, Limit: other.Limit}
	ck := Check{Measured: newRow(got.Prediction, 0, 0), Predicted: newRow(m.Predict(set), 0, 0)}
	if set.Limit == 0 && set.GOGC > 0 {
		r := newRow(m.Simple(set), 0, 0)
		ck.Simple = &r
	}
	c.Checks = append(c.Checks, ck)
	return nil
}

func (c *Comparison) summarise() {
	c.Errors = map[string]Errors{}
	add := func(name string, pick func(Check) (got, want float64, ok bool)) {
		var e Errors
		n := 0
		for _, k := range c.Checks {
			got, want, ok := pick(k)
			if !ok || want == 0 {
				continue
			}
			x := math.Abs(got/want - 1)
			e.Mean += x
			e.Worst = max(e.Worst, x)
			n++
		}
		if n > 0 {
			e.Mean /= float64(n)
			c.Errors[name] = e
		}
	}
	add("gc_cpu", func(k Check) (float64, float64, bool) {
		return k.Predicted.GCCPU, k.Measured.GCCPU, !k.Predicted.Thrashing
	})
	add("heap_at_gc", func(k Check) (float64, float64, bool) {
		return k.Predicted.PeakAtGC, k.Measured.PeakAtGC, !k.Predicted.Thrashing
	})
	add("peak_rss", func(k Check) (float64, float64, bool) {
		return k.Predicted.PeakRSS, k.Measured.PeakRSS, k.Predicted.PeakRSS > 0
	})
	add("gc_cpu_rule_of_thumb", func(k Check) (float64, float64, bool) {
		if k.Simple == nil {
			return 0, 0, false
		}
		return k.Simple.GCCPU, k.Measured.GCCPU, true
	})
	add("heap_at_gc_rule_of_thumb", func(k Check) (float64, float64, bool) {
		if k.Simple == nil {
			return 0, 0, false
		}
		return k.Simple.PeakAtGC, k.Measured.PeakAtGC, true
	})
	add("peak_rss_rule_of_thumb", func(k Check) (float64, float64, bool) {
		if k.Simple == nil {
			return 0, 0, false
		}
		return k.Simple.PeakRSS, k.Measured.PeakRSS, k.Simple.PeakRSS > 0
	})
}

// JSON writes the comparison for other programs.
func (c *Comparison) JSON(w io.Writer) error {
	c.summarise()
	return writeJSON(w, c)
}

// Text writes the comparison for people.
func (c *Comparison) Text(w io.Writer) error {
	c.summarise()
	b := &strings.Builder{}
	fmt.Fprintf(b, "Recorded at GOGC=%s: %.0f collections, %s of GC CPU, largest heap %s\n\n",
		c.Recorded.GOGC, c.Recorded.Collections, seconds(c.Recorded.GCCPU), units.Bytes(c.Recorded.PeakAtGC))
	tw := tabwriter.NewWriter(b, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprint(tw, "GOGC\tGOMEMLIMIT\tGC CPU measured\tpredicted\terror\theap at GC measured\tpredicted\terror\tpeak RSS measured\tpredicted\terror\t\n")
	for _, k := range c.Checks {
		cpu, cpuErr := seconds(k.Predicted.GCCPU), percent(k.Predicted.GCCPU, k.Measured.GCCPU)
		if k.Predicted.Thrashing {
			cpu, cpuErr = "thrashing", "-"
		}
		heap, heapErr := units.Bytes(k.Predicted.PeakAtGC), percent(k.Predicted.PeakAtGC, k.Measured.PeakAtGC)
		if k.Predicted.Thrashing {
			heap, heapErr = "-", "-"
		}
		rssGot, rss, rssErr := "-", "-", "-"
		if k.Measured.PeakRSS > 0 {
			rssGot = units.Bytes(k.Measured.PeakRSS)
		}
		if k.Predicted.PeakRSS > 0 && k.Measured.PeakRSS > 0 {
			rss, rssErr = units.Bytes(k.Predicted.PeakRSS), percent(k.Predicted.PeakRSS, k.Measured.PeakRSS)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t\n", k.Measured.GOGC, k.Measured.Limit,
			seconds(k.Measured.GCCPU), cpu, cpuErr,
			units.Bytes(k.Measured.PeakAtGC), heap, heapErr,
			rssGot, rss, rssErr)
	}
	tw.Flush()
	b.WriteString("\nError, mean and worst:\n")
	for _, x := range []struct{ key, label string }{
		{"gc_cpu", "GC CPU"}, {"gc_cpu_rule_of_thumb", "GC CPU, rule of thumb"},
		{"heap_at_gc", "heap at GC"}, {"heap_at_gc_rule_of_thumb", "heap at GC, rule of thumb"}, {"peak_rss", "peak RSS"}, {"peak_rss_rule_of_thumb", "peak RSS, rule of thumb"},
	} {
		if e, ok := c.Errors[x.key]; ok {
			fmt.Fprintf(b, "  %-25s %3.0f%%  %3.0f%%\n", x.label, 100*e.Mean, 100*e.Worst)
		}
	}
	notes(b, c.Notes)
	_, err := io.WriteString(w, b.String())
	return err
}

func percent(got, want float64) string {
	if want == 0 {
		return "-"
	}
	return fmt.Sprintf("%+.0f%%", 100*(got/want-1))
}
