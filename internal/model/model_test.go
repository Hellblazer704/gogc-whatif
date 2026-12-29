package model

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/Hellblazer704/gogc-whatif/internal/trace"
)

// steady makes the recording of a program that keeps `live` bytes, allocates
// `rate` bytes a second for `seconds`, and is collected at the given GOGC.
func steady(live, rate, seconds float64, gogc int, warm bool) *trace.Recording {
	rec := &trace.Recording{GOGC: gogc, Known: true, Meta: &trace.Meta{Wall: seconds, CPU: seconds, PeakRSS: int64(live*2 + 30*mib), PeakAnon: int64(live*2 + 20*mib)}}
	heap, at := 0.0, 0.0
	num := 1
	if warm {
		num = 1000
	}
	for {
		goal := max(live*(1+float64(gogc)/100), 4*mib*float64(gogc)/100)
		if num == 1 {
			goal = max(live, 4*mib*float64(gogc)/100)
		}
		at += (goal - heap) / rate
		if at > seconds {
			break
		}
		rec.Cycles = append(rec.Cycles, trace.Cycle{
			Num: num, At: time.Duration(at * 1e9), Procs: 4,
			Trigger: goal, End: goal, Marked: live, Goal: goal,
			MarkWall: 10 * time.Millisecond, Dedic: 10 * time.Millisecond, Idle: 10 * time.Millisecond,
		})
		heap = live
		num++
	}
	return rec
}

func build(t *testing.T, rec *trace.Recording) *Model {
	t.Helper()
	m, err := New(rec)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func near(t *testing.T, what string, got, want, tol float64) {
	t.Helper()
	if math.Abs(got-want) > tol*want {
		t.Errorf("%s: got %.4g, want %.4g within %.0f%%", what, got, want, 100*tol)
	}
}

// With a constant live heap the answer is known: a collection every
// live*GOGC/100 bytes.
func TestSteadyProgramMatchesArithmetic(t *testing.T) {
	const live, rate, seconds = 200 * mib, 100 * mib, 300.0
	for _, warm := range []bool{false, true} {
		m := build(t, steady(live, rate, seconds, 100, warm))
		for _, g := range []int{50, 100, 200, 400} {
			p := m.Predict(Setting{GOGC: g})
			want := rate * m.Window() / (live * float64(g) / 100)
			near(t, "collections", p.Cycles, want, 0.1)
			near(t, "GC CPU", p.GCCPU.Seconds(), want*0.02, 0.1)
			near(t, "peak heap", p.PeakHeap, live*(1+float64(g)/100), 0.1)
			if p.CPULow > p.GCCPU || p.CPUHigh < p.GCCPU {
				t.Errorf("GOGC=%d: %v outside %v to %v", g, p.GCCPU, p.CPULow, p.CPUHigh)
			}
		}
	}
}

func TestReproducesItsOwnRecording(t *testing.T) {
	m := build(t, steady(80*mib, 60*mib, 60, 100, false))
	got, want := m.Predict(Setting{GOGC: 100}), m.Recorded()
	near(t, "collections", got.Cycles, want.Cycles, 0.1)
	near(t, "GC CPU", got.GCCPU.Seconds(), want.GCCPU.Seconds(), 0.1)
	near(t, "peak heap", got.PeakAtGC, want.PeakAtGC, 0.1)
}

func TestHigherGOGCNeverCollectsMore(t *testing.T) {
	for _, live := range []float64{1 * mib, 5 * mib, 50 * mib, 700 * mib} {
		m := build(t, steady(live, 300*mib, 60, 100, true))
		last := math.Inf(1)
		for g := 10; g <= 1000; g += 10 {
			n := m.Predict(Setting{GOGC: g}).Cycles
			if n > last*1.0001 {
				t.Errorf("live %.0f MiB: GOGC=%d collects %.2f times, more than the setting below (%.2f)", live/mib, g, n, last)
			}
			last = n
		}
	}
}

func TestMemoryLimit(t *testing.T) {
	m := build(t, steady(200*mib, 100*mib, 120, 100, true))
	loose := m.Predict(Setting{GOGC: 100, Limit: 4 << 30})
	none := m.Predict(Setting{GOGC: 100})
	if loose.Cycles != none.Cycles || loose.LimitShare != 0 {
		t.Errorf("a limit far away changed the result: %+v against %+v", loose, none)
	}
	last := 0.0
	for _, l := range []int64{800, 600, 400, 300} {
		p := m.Predict(Setting{GOGC: trace.GCOff, Limit: l << 20})
		if p.Thrash {
			t.Errorf("limit %d MiB should fit", l)
		}
		if p.PeakRSS > float64((l+15)<<20) {
			t.Errorf("limit %d MiB: predicted %0.f MiB resident", l, p.PeakRSS/mib)
		}
		if p.Cycles <= last {
			t.Errorf("limit %d MiB: %.1f collections, no more than at a higher limit", l, p.Cycles)
		}
		last = p.Cycles
	}
	if p := m.Predict(Setting{GOGC: trace.GCOff, Limit: 200 << 20}); !p.Thrash {
		t.Errorf("a limit equal to the live heap should be reported as thrashing: %+v", p)
	}
}

// Objects allocated while marking survive that collection. A recording at a
// setting that kept that share small must not carry it over unchanged.
func TestAssistsHideDemand(t *testing.T) {
	c := trace.Cycle{Procs: 4, MarkWall: 10 * time.Millisecond, Dedic: 10 * time.Millisecond}
	if got := unhindered(c); math.Abs(got-1) > 1e-9 {
		t.Errorf("without assists the ratio is %v, want 1", got)
	}
	c.Assist = 10 * time.Millisecond // a quarter of the machine
	if got := unhindered(c); math.Abs(got-3) > 1e-9 {
		t.Errorf("half of the CPU on marking: ratio %v, want 3", got)
	}
}

func TestPeriodicCollections(t *testing.T) {
	// So little is allocated that only the two-minute timer collects.
	rec := steady(100*mib, 0.01*mib, 1, 100, true)
	for i := 0; i < 6; i++ {
		rec.Cycles = append(rec.Cycles, trace.Cycle{Num: 1000 + i, At: time.Duration(i) * 120 * time.Second, Procs: 4,
			Trigger: 101 * mib, End: 101 * mib, Marked: 100 * mib, Goal: 200 * mib, MarkWall: time.Millisecond, Dedic: 10 * time.Millisecond})
	}
	rec.Meta.Wall = 601
	m := build(t, rec)
	near(t, "collections", m.Predict(Setting{GOGC: 400}).Cycles, 5, 0.25)
}

func TestExplicitCollectionsStay(t *testing.T) {
	rec := steady(50*mib, 10*mib, 600, 100, false)
	n := 0
	for i := range rec.Cycles {
		if i%4 == 3 {
			rec.Cycles[i].Forced = true
			n++
		}
	}
	if p := build(t, rec).Predict(Setting{GOGC: 1000}); p.Cycles < float64(n)-0.01 {
		t.Errorf("%.1f collections, but the program asks for %d itself", p.Cycles, n)
	}
}

func TestTooShort(t *testing.T) {
	rec := steady(50*mib, 10*mib, 60, 100, false)
	rec.Cycles = rec.Cycles[:2]
	if _, err := New(rec); !errors.Is(err, ErrTooShort) {
		t.Errorf("got %v", err)
	}
	if got, err := Measure(rec); err != nil || got.Cycles != 2 {
		t.Errorf("Measure: %+v, %v", got, err)
	}
}

func FuzzPredict(f *testing.F) {
	f.Add(50.0, 10.0, 100, int64(0))
	f.Add(5.0, 500.0, 25, int64(64))
	f.Add(300.0, 100.0, -1, int64(200))
	f.Fuzz(func(t *testing.T, live, rate float64, gogc int, limit int64) {
		if !(live >= 0 && live < 4096) || !(rate > 1 && rate < 4096) || gogc < -1 || gogc == 0 || gogc > 1e6 || limit < 0 || limit > 1<<20 || gogc < 0 && limit == 0 {
			return
		}
		m, err := New(steady(live*mib, rate*mib, 20, 100, false))
		if err != nil {
			return
		}
		p := m.Predict(Setting{GOGC: gogc, Limit: limit << 20})
		for _, v := range []float64{p.Cycles, p.PeakHeap, p.PeakRSS, p.GCCPU.Seconds()} {
			if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
				t.Fatalf("live %v rate %v GOGC %d limit %d: %+v", live, rate, gogc, limit, p)
			}
		}
	})
}
