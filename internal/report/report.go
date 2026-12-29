// Package report prints predictions and comparisons.
package report

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strings"
	"text/tabwriter"

	"github.com/Hellblazer704/gogc-whatif/internal/model"
	"github.com/Hellblazer704/gogc-whatif/internal/trace"
	"github.com/Hellblazer704/gogc-whatif/internal/units"
)

// Row is one setting. GC CPU is in seconds over the recorded work.
type Row struct {
	GOGC        string  `json:"gogc"`
	Limit       string  `json:"gomemlimit"`
	GCCPU       float64 `json:"gc_cpu_seconds,omitempty"`
	GCCPULow    float64 `json:"gc_cpu_seconds_low,omitempty"`
	GCCPUHigh   float64 `json:"gc_cpu_seconds_high,omitempty"`
	GCShare     float64 `json:"gc_cpu_percent,omitempty"` // of the program's CPU
	IdleCPU     float64 `json:"gc_idle_cpu_seconds,omitempty"`
	Collections float64 `json:"collections,omitempty"`
	PeakHeap    float64 `json:"peak_heap_bytes,omitempty"`
	PeakAtGC    float64 `json:"peak_heap_at_gc_bytes,omitempty"`
	PeakRSS     float64 `json:"peak_rss_bytes,omitempty"`
	Thrashing   bool    `json:"thrashing"`
	LimitShare  float64 `json:"limit_bound_share,omitempty"`
}

// Prediction is the answer of the predict command.
type Prediction struct {
	Recorded   Row      `json:"recorded"`
	Seconds    float64  `json:"recorded_seconds"`
	CPU        float64  `json:"program_cpu_seconds,omitempty"`
	Rows       []Row    `json:"predictions"`
	Suggestion string   `json:"suggestion,omitempty"`
	Notes      []string `json:"notes,omitempty"`
}

func newRow(p model.Prediction, cpu, recordedGC float64) Row {
	if p.Thrash {
		return Row{GOGC: units.GOGC(p.GOGC), Limit: units.Limit(p.Limit), Thrashing: true}
	}
	r := Row{
		GOGC: units.GOGC(p.GOGC), Limit: units.Limit(p.Limit), GCCPU: p.GCCPU.Seconds(), IdleCPU: p.IdleCPU.Seconds(),
		GCCPULow: p.CPULow.Seconds(), GCCPUHigh: p.CPUHigh.Seconds(),
		Collections: p.Cycles, PeakHeap: p.PeakHeap, PeakAtGC: p.PeakAtGC, PeakRSS: p.PeakRSS,
		LimitShare: p.LimitShare,
	}
	if cpu > 0 {
		r.GCShare = 100 * r.GCCPU / max(cpu-recordedGC+r.GCCPU, r.GCCPU)
	}
	return r
}

// NewPrediction runs the model for each setting.
func NewPrediction(m *model.Model, rec *trace.Recording, list []model.Setting) *Prediction {
	got := m.Recorded()
	p := &Prediction{Seconds: m.Window(), Notes: append([]string(nil), rec.Notes...)}
	if rec.Meta != nil {
		p.CPU = rec.Meta.CPU
	}
	p.Recorded = newRow(got, p.CPU, got.GCCPU.Seconds())
	few, limits := false, false
	for _, s := range list {
		q := m.Predict(s)
		p.Rows = append(p.Rows, newRow(q, p.CPU, got.GCCPU.Seconds()))
		few = few || q.Cycles < 10
		limits = limits || s.Limit > 0
	}
	if got.Cycles < 20 {
		p.Notes = append(p.Notes, fmt.Sprintf("only %.0f collections were recorded, so GC CPU here can be several times off; record for longer, or at a lower GOGC, to get at least 20", got.Cycles))
	}
	if few {
		p.Notes = append(p.Notes, "rows with fewer than 10 collections can be off by a whole collection")
	}
	if limits && p.Recorded.PeakRSS == 0 {
		p.Notes = append(p.Notes, "this log has no memory measurement, so memory outside the heap is taken as zero and limits look roomier than they are; use gogc-whatif record on Linux")
	}
	return p
}

// margin is left free under a memory budget.
const margin = 0.10

// worthwhile is the share of the program's CPU that must be saved for a higher
// GOGC, and the memory it takes, to be worth it.
const worthwhile = 0.005

// Suggest picks the lowest GOGC that gets nearly all of the CPU saving the
// budget allows.
func (p *Prediction) Suggest(m *model.Model, budget int64) {
	if p.Recorded.PeakRSS == 0 {
		p.Suggestion = "no suggestion: this log has no memory measurement; use gogc-whatif record on Linux"
		return
	}
	room := float64(budget) * (1 - margin)
	limit := int64(room) >> 20 << 20
	var fits []model.Prediction
	cheapest := math.Inf(1)
	for g := 25; g <= 1000; g += 25 {
		if q := m.Predict(model.Setting{GOGC: g}); q.PeakRSS <= room {
			fits = append(fits, q)
			cheapest = min(cheapest, q.GCCPU.Seconds())
		}
	}
	best := model.Prediction{}
	for _, q := range fits {
		if q.GCCPU.Seconds() <= cheapest+worthwhile*p.CPU {
			best = q
			break
		}
	}
	if best.GOGC == 0 {
		p.Suggestion = fmt.Sprintf("nothing fits %s with %.0f%% to spare: even GOGC=25 is predicted to reach %s",
			units.Bytes(float64(budget)), 100*margin, units.Bytes(m.Predict(model.Setting{GOGC: 25}).PeakRSS))
		return
	}
	change := ""
	if g := p.Recorded.GCCPU; g > 0 {
		change = fmt.Sprintf(", GC CPU %+.0f%%", 100*(best.GCCPU.Seconds()/g-1))
	}
	p.Suggestion = fmt.Sprintf("GOGC=%d GOMEMLIMIT=%s: predicted peak RSS %s of %s%s",
		best.GOGC, units.Limit(limit), units.Bytes(best.PeakRSS), units.Bytes(float64(budget)), change)
}

// JSON writes the prediction for other programs.
func (p *Prediction) JSON(w io.Writer) error { return writeJSON(w, p) }

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// Text writes the prediction for people.
func (p *Prediction) Text(w io.Writer) error {
	b := &strings.Builder{}
	fmt.Fprintf(b, "Recorded %.1fs at GOGC=%s", p.Seconds, p.Recorded.GOGC)
	if p.Recorded.Limit != "off" {
		fmt.Fprintf(b, " GOMEMLIMIT=%s", p.Recorded.Limit)
	}
	fmt.Fprintf(b, ": %.0f collections, %s of GC CPU", p.Recorded.Collections, seconds(p.Recorded.GCCPU))
	if p.CPU > 0 {
		fmt.Fprintf(b, " (%.1f%% of the program's %s)", p.Recorded.GCShare, seconds(p.CPU))
	}
	b.WriteString("\n\nPredicted for the same work:\n\n")
	tw := tabwriter.NewWriter(b, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprint(tw, "GOGC\tGOMEMLIMIT\tGC CPU\trange\tvs now\tGC share\tcollections\tpeak heap\tpeak RSS\t\n")
	for _, r := range p.Rows {
		vs, share, rss, cpu, span := "-", "-", "-", seconds(r.GCCPU), "-"
		if r.GCCPUHigh > r.GCCPULow {
			span = seconds(r.GCCPULow) + " to " + seconds(r.GCCPUHigh)
		}
		if p.Recorded.GCCPU > 0 {
			vs = fmt.Sprintf("%+.0f%%", 100*(r.GCCPU/p.Recorded.GCCPU-1))
		}
		if p.CPU > 0 {
			share = fmt.Sprintf("%.1f%%", r.GCShare)
		}
		if r.PeakRSS > 0 {
			rss = units.Bytes(r.PeakRSS)
		}
		n, heap := count(r.Collections), units.Bytes(r.PeakHeap)
		if r.Thrashing {
			cpu, span, vs, share, n, heap, rss = "thrashing", "-", "-", "-", "-", "-", "over limit"
		}
		mark := ""
		if r.GOGC == p.Recorded.GOGC && r.Limit == p.Recorded.Limit {
			mark = " <- now"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", r.GOGC, r.Limit, cpu, span, vs, share, n, heap, rss, mark)
	}
	tw.Flush()
	for _, r := range p.Rows {
		if r.Thrashing {
			b.WriteString("\nthrashing: the live heap does not fit under the limit, so the collector would run back to back.\nThe runtime caps it at about half of the CPU, and the program will use more memory than the limit.\n")
			break
		}
	}
	if p.Suggestion != "" {
		fmt.Fprintf(b, "\nSuggestion: %s\n", p.Suggestion)
	}
	notes(b, p.Notes)
	_, err := io.WriteString(w, b.String())
	return err
}

func notes(b *strings.Builder, list []string) {
	if len(list) > 0 {
		b.WriteString("\n")
	}
	for _, n := range list {
		fmt.Fprintf(b, "Note: %s.\n", n)
	}
}

func seconds(v float64) string {
	if v < 10 {
		return fmt.Sprintf("%.3gs", v)
	}
	return fmt.Sprintf("%.1fs", v)
}

func count(v float64) string {
	if v < 10 && v != math.Trunc(v) {
		return fmt.Sprintf("%.1f", v)
	}
	return fmt.Sprintf("%.0f", v)
}
