// Package model replays a recorded allocation history through a model of the Go
// garbage collector's pacer at a different GOGC or GOMEMLIMIT.
//
// The clock of the simulation is bytes allocated, not seconds. A program that
// does the same work allocates the same bytes whatever the collector is doing,
// so the live heap and the cost of a collection are functions of how much has
// been allocated so far, and only the places where collections happen move.
package model

import (
	"errors"
	"math"
	"sort"
	"time"

	"github.com/Hellblazer704/gogc-whatif/internal/trace"
)

const (
	mib = 1 << 20

	// Constants of runtime/mgcpacer.go.
	sweepMinHeapDistance = 1 * mib
	minTriggerRatio      = 45.0 / 64
	maxTriggerRatio      = 61.0 / 64
	limitHeadroomRatio   = 0.03
	limitHeadroomMin     = 1 * mib
	forcePeriod          = 120 * time.Second

	// maxWaste bounds the heap the runtime counts as allocated after every
	// collection although the program did not ask for it: each P starts over
	// with fresh spans, which count in full from the moment they are handed
	// out, and sync.Pools are emptied. Per P, it was 0.16 MiB in etcd, 0.27 to
	// 0.39 in Caddy and 0.34 in staticcheck. One recording does not show which
	// it is, so the replays try values from none to this.
	maxWaste = 0.35 * mib

	// untouched is memory the runtime has mapped, and counts towards the memory
	// limit, but never written to, so the resident set does not show it.
	// Measured as 3.4 to 0.9 MiB for heaps of 0 to 100 MiB on Go 1.27.
	untouched = 3 * mib

	// maxStuck is how many collections in a row without room to allocate it
	// takes to call it thrashing.
	maxStuck = 10

	maxCycles = 5_000_000
)

// Setting is one configuration to predict.
type Setting struct {
	GOGC  int   // trace.GCOff for off
	Limit int64 // GOMEMLIMIT in bytes, 0 for none
}

// Prediction is what the model expects a setting to do over the recorded work.
type Prediction struct {
	Setting
	Cycles   float64
	GCCPU    time.Duration
	IdleCPU  time.Duration // part of GCCPU that ran on otherwise idle cores
	PeakHeap float64
	// PeakAtGC is the largest heap at the end of a collection. The heap can grow
	// past it before the program exits; the GC log never shows that part.
	PeakAtGC float64
	PeakRSS  float64 // 0 when the recording has no memory measurement
	// CPULow and CPUHigh are the range of GCCPU when goals move by a few percent.
	CPULow, CPUHigh time.Duration
	// Thrash is set when the live heap does not fit under the memory limit, so
	// that collections would run back to back. The other numbers then mean
	// nothing: the replay stops there.
	Thrash bool
	// LimitShare is the fraction of cycles whose goal was set by the limit.
	LimitShare float64
}

// point is the state of the program after a given number of allocated bytes.
type point struct {
	alloc           float64
	at              float64 // seconds
	reach           float64 // live heap without what was allocated while marking
	extra           float64 // stacks + globals
	demand          float64 // what the program would allocate while marking, unhindered
	runway          float64
	growth          float64 // heap growth from one collection to the next
	cpu, idle, wall float64 // of one collection, seconds
}

// Model is a recording turned into functions of bytes allocated.
type Model struct {
	pts    []point
	forced []float64 // allocation clock of explicit runtime.GC() calls
	total  float64   // bytes allocated in the recording
	cold   bool      // the recording starts with the process
	start  float64   // seconds, when the modelled window begins
	procs  float64

	rec      *trace.Recording
	peak     float64 // recorded peak heap
	overhead float64 // anonymous memory that is not heap objects
	hasRSS   bool
}

// ErrTooShort means there is not enough to model.
var ErrTooShort = errors.New("fewer than 3 GC cycles recorded: record for longer, or record at a lower GOGC such as 25")

// New builds a model from a recording.
func New(rec *trace.Recording) (*Model, error) {
	cs := rec.Cycles
	if len(cs) < 3 {
		return nil, ErrTooShort
	}
	m := &Model{rec: rec, cold: cs[0].Num == 1, procs: float64(cs[0].Procs)}
	alloc, prevLive := 0.0, 0.0
	if !m.cold {
		// Nothing is known about what came before, so start at the end of the
		// first cycle, with its live heap.
		m.start = secs(cs[0].At + cs[0].MarkWall)
		prevLive = cs[0].Marked
		m.pts = append(m.pts, newPoint(cs[0], 0))
		m.pts[0].growth = cs[1].End - prevLive
		cs = cs[1:]
	}
	for _, c := range cs {
		if grown := c.End - prevLive; grown > 0 {
			alloc += grown
		}
		p := newPoint(c, alloc)
		p.growth = max(c.End-prevLive, 0)
		prevLive = c.Marked
		m.pts = append(m.pts, p)
		if c.Forced {
			m.forced = append(m.forced, alloc-max(c.End-c.Trigger, 0))
		}
		m.peak = max(m.peak, c.End)
	}
	m.total = alloc + m.tail(prevLive)
	if mt := rec.Meta; mt != nil && mt.PeakAnon > 0 {
		m.hasRSS = true
		m.overhead = max(float64(mt.PeakAnon)-max(m.peak, prevLive+m.total-alloc), 0)
	}
	return m, nil
}

func newPoint(c trace.Cycle, alloc float64) point {
	during := max(c.End-c.Trigger, 0)
	return point{
		alloc: alloc, at: secs(c.At + c.MarkWall),
		reach: max(c.Marked-during, 0), extra: c.Stacks + c.Globals,
		demand: during * unhindered(c), runway: c.Runway,
		cpu: secs(c.CPU()), idle: secs(c.Idle), wall: secs(c.MarkWall),
	}
}

// unhindered is how much more the program would have allocated during a
// collection had it not been made to help with marking.
//
// Near the heap goal the runtime charges allocating goroutines for marking
// work. That both slows allocation and shortens the collection, so a recording
// at a low GOGC understates what happens at a high one. The ratio follows from
// the runtime's own cons/mark definition (gcControllerState.endCycle): bytes
// allocated per second of program CPU over bytes marked per second of GC CPU
// stays the same whoever does the marking.
func unhindered(c trace.Cycle) float64 {
	capacity := secs(c.MarkWall) * float64(c.Procs)
	if capacity <= 0 {
		return 1
	}
	const background = 0.25
	assist := min(secs(c.Assist)/capacity, 0.7)
	idle := min(secs(c.Idle)/capacity, 1-background-assist)
	return (background + assist + idle) / (1 - background - assist) * (1 - background) / (background + idle)
}

// tail estimates what was allocated between the last collection and the end of
// the process, which no log line covers: the recent rate, capped by the fact
// that it did not cause another collection.
func (m *Model) tail(live float64) float64 {
	mt, n := m.rec.Meta, len(m.pts)
	if mt == nil || mt.Wall == 0 || n < 2 {
		return 0
	}
	last, prev := m.pts[n-1], m.pts[n-2]
	if last.at <= prev.at {
		return 0
	}
	rate := (last.alloc - prev.alloc) / (last.at - prev.at)
	left := max(mt.Wall-last.at, 0)
	_, trigger, _ := m.pace(live, last, scaled{gogc: float64(m.rec.GOGC), limit: float64(m.rec.Limit)})
	return min(rate*left, max(trigger-live, 0))
}

// at interpolates the program's state on the allocation clock.
func (m *Model) at(alloc float64) point {
	i := sort.Search(len(m.pts), func(i int) bool { return m.pts[i].alloc >= alloc })
	if i == 0 {
		return m.pts[0]
	}
	if i == len(m.pts) {
		return m.pts[i-1]
	}
	a, b := m.pts[i-1], m.pts[i]
	if b.alloc <= a.alloc {
		return b
	}
	f := (alloc - a.alloc) / (b.alloc - a.alloc)
	mix := func(x, y float64) float64 { return x + (y-x)*f }
	return point{
		alloc: alloc, at: mix(a.at, b.at), reach: mix(a.reach, b.reach), extra: mix(a.extra, b.extra),
		demand: mix(a.demand, b.demand), runway: mix(a.runway, b.runway),
		growth: mix(a.growth, b.growth),
		cpu:    mix(a.cpu, b.cpu), idle: mix(a.idle, b.idle), wall: mix(a.wall, b.wall),
	}
}

// pace is the runtime's rule for the heap goal and the trigger, given the live
// heap left by the previous collection.
func (m *Model) pace(live float64, p point, s scaled) (goal, trigger float64, byLimit bool) {
	goal = math.Inf(1)
	if s.gogc >= 0 {
		g := s.gogc / 100
		goal = max(live+(live+p.extra)*g, trace.HeapMinimum*g, live+sweepMinHeapDistance)
	}
	if s.limit > 0 {
		room := s.limit - m.overhead - untouched
		room -= max(room*limitHeadroomRatio, limitHeadroomMin)
		if room < goal {
			goal, byLimit = max(room, live), true
		}
	}
	if math.IsInf(goal, 1) {
		return goal, goal, false
	}
	lo := live + (goal-live)*minTriggerRatio
	hi := max(live+(goal-live)*maxTriggerRatio, goal-trace.HeapMinimum)
	return goal, min(max(goal-p.runway, lo), hi), byLimit
}

// Where collections fall relative to the program's phases is partly luck: a
// program that ends just before a large collection saves all of it. So each
// setting is replayed with goals a little lower and higher, and the answer is
// the average, with the extremes as its range.
const (
	replays    = 9
	goalJitter = 0.08
	limJitter  = 0.02
)

// Predict replays the recorded work under s.
func (m *Model) Predict(s Setting) Prediction {
	var sum Prediction
	for i := 0; i < replays; i++ {
		off := 2*float64(i)/(replays-1) - 1 // -1 to 1
		p := m.replay(scaled{
			gogc: float64(s.GOGC) * (1 + goalJitter*off), limit: float64(s.Limit) * (1 + limJitter*off),
			// In a different order, so that it does not move with the goals.
			waste: maxWaste * m.procs * float64(i*4%replays) / (replays - 1),
		})
		if i == 0 {
			sum.CPULow, sum.CPUHigh = p.GCCPU, p.GCCPU
		}
		sum.CPULow, sum.CPUHigh = min(sum.CPULow, p.GCCPU), max(sum.CPUHigh, p.GCCPU)
		sum.Cycles += p.Cycles / replays
		sum.GCCPU += p.GCCPU / replays
		sum.IdleCPU += p.IdleCPU / replays
		sum.PeakHeap += p.PeakHeap / replays
		sum.PeakAtGC += p.PeakAtGC / replays
		sum.PeakRSS += p.PeakRSS / replays
		sum.LimitShare += p.LimitShare / replays
		sum.Thrash = sum.Thrash || p.Thrash
	}
	sum.Setting = s
	return sum
}

// scaled is a Setting that need not be a whole number, and the waste to assume.
type scaled struct{ gogc, limit, waste float64 }

func (m *Model) replay(s scaled) Prediction {
	var out Prediction
	var (
		alloc, live float64
		cpu, idle   float64
		byLimit     int
		stuck       int
		forced      = m.forced
		lastGC      = m.start
	)
	state := m.at(0)
	if m.cold {
		state = point{extra: state.extra, growth: state.growth}
	} else {
		live = m.rec.Cycles[0].Marked
	}
	tail := live
	for out.Cycles < maxCycles {
		goal, trigger, limited := m.pace(live, state, s)
		waste := min(s.waste, (goal-live)/2, state.growth/2)
		// The recording's own waste is part of its allocation clock, so the
		// clock runs this much faster than the program's real allocations.
		clock := 1.0
		if state.growth > 0 {
			clock = state.growth / (state.growth - min(s.waste, state.growth/2))
		}
		next := alloc + max(trigger-live-waste, 0)*clock
		isForced := false
		if len(forced) > 0 && forced[0] <= next {
			next, isForced = max(forced[0], alloc), true
			forced = forced[1:]
		} else if t, ok := m.periodic(lastGC, alloc, next); ok {
			next, isForced = t, true
		}
		if next >= m.total {
			// The work ends before the next collection does. In a window cut
			// out of a longer run, count the part of it that was used up.
			if !m.cold && next > alloc && !math.IsInf(next, 1) {
				f := (m.total - alloc) / (next - alloc)
				p := m.at(m.total)
				cpu, idle, out.Cycles = cpu+f*p.cpu, idle+f*p.idle, out.Cycles+f
			}
			tail = live + waste + (m.total-alloc)/clock
			break
		}
		p := m.at(next)
		during := p.demand
		if !isForced {
			// Allocation is made to pay for marking as the goal comes near, so
			// in a steady state it does not go past it. A growing heap may.
			allowed := goal - (live + waste + (next-alloc)/clock)
			if grown := p.reach - state.reach; grown > 0 {
				allowed += grown
			}
			during = min(during, max(allowed, 0))
		}
		if next+during*clock <= alloc {
			// No room at all: each collection only lets the allocations of a
			// single span through.
			during = 8 << 10
			if limited {
				if stuck++; stuck > maxStuck {
					out.Thrash = true
					break
				}
			}
		}
		end := next + during*clock
		out.PeakAtGC = max(out.PeakAtGC, live+waste+(end-alloc)/clock)
		p = m.at(end)
		cpu += p.cpu
		idle += p.idle
		out.Cycles++
		if limited {
			byLimit++
		}
		// Everything allocated while marking survives the collection, needed
		// or not.
		alloc, live, state, lastGC = end, p.reach+during, p, p.at
	}
	out.GCCPU, out.IdleCPU = dur(cpu), dur(idle)
	// Past half of the CPU the runtime's limiter steps in and lets the heap go
	// over the limit instead.
	overloaded := byLimit > 0 && cpu > m.procs*m.Window()/2
	out.Thrash = out.Thrash || overloaded
	if out.Cycles > 0 {
		out.LimitShare = float64(byLimit) / out.Cycles
	}
	peak := max(out.PeakAtGC, tail)
	out.PeakHeap = peak
	if m.hasRSS {
		mt := m.rec.Meta
		out.PeakRSS = peak + m.overhead + float64(mt.PeakRSS-mt.PeakAnon)
	}
	return out
}

// periodic finds the collection the runtime forces when none has happened for
// two minutes.
func (m *Model) periodic(last, alloc, next float64) (float64, bool) {
	due := last + forcePeriod.Seconds()
	if m.at(min(next, m.total)).at <= due {
		return 0, false
	}
	i := sort.Search(len(m.pts), func(i int) bool { return m.pts[i].at >= due })
	if i == 0 || i == len(m.pts) {
		return 0, false
	}
	a, b := m.pts[i-1], m.pts[i]
	t := a.alloc
	if b.at > a.at {
		t += (b.alloc - a.alloc) * (due - a.at) / (b.at - a.at)
	}
	return max(t, alloc), t < next
}

// Simple is the rule of thumb of the Go GC guide applied to the recorded
// totals: GC CPU goes with 1/GOGC and peak heap with 1+GOGC/100. It is the
// baseline the replay has to beat.
func (m *Model) Simple(s Setting) Prediction {
	from, to := float64(m.rec.GOGC), float64(s.GOGC)
	cpu := m.Recorded().GCCPU.Seconds()
	out := Prediction{Setting: s, GCCPU: dur(cpu * from / to), Cycles: float64(len(m.rec.Cycles)) * from / to}
	out.PeakHeap = m.peak * (1 + to/100) / (1 + from/100)
	out.PeakAtGC = out.PeakHeap
	if m.hasRSS {
		out.PeakRSS = float64(m.rec.Meta.PeakRSS) + out.PeakHeap - m.peak
	}
	return out
}

// Window is how many seconds of the program's life the model covers.
func (m *Model) Window() float64 {
	end := m.pts[len(m.pts)-1].at
	if mt := m.rec.Meta; mt != nil {
		end = max(end, mt.Wall)
	}
	return end - m.start
}

// Procs is GOMAXPROCS during the recording.
func (m *Model) Procs() float64 { return m.procs }

// Cold reports whether the recording starts with the process.
func (m *Model) Cold() bool { return m.cold }

// Recorded sums up what actually happened in the modelled part of the recording.
func (m *Model) Recorded() Prediction {
	out := Prediction{Setting: Setting{m.rec.GOGC, m.rec.Limit}, PeakHeap: m.peak, PeakAtGC: m.peak}
	cs := m.rec.Cycles
	if !m.cold {
		cs = cs[1:]
	}
	for _, c := range cs {
		out.Cycles++
		out.GCCPU += c.CPU()
		out.IdleCPU += c.Idle
	}
	// A window cut out of a longer run rarely starts or ends on a collection,
	// so scale from the span the collections cover to the whole window.
	if n := len(m.pts); !m.cold && m.rec.Meta != nil && m.pts[n-1].at > m.start {
		f := max((m.rec.Meta.Wall-m.start)/(m.pts[n-1].at-m.start), 1)
		out.Cycles *= f
		out.GCCPU = dur(out.GCCPU.Seconds() * f)
		out.IdleCPU = dur(out.IdleCPU.Seconds() * f)
	}
	if m.hasRSS {
		out.PeakRSS = float64(m.rec.Meta.PeakRSS)
	}
	return out
}

func secs(d time.Duration) float64 { return d.Seconds() }
func dur(s float64) time.Duration  { return time.Duration(s * float64(time.Second)) }

// Measurement is what a run at some setting actually did.
type Measurement struct {
	Prediction
	Window float64 // seconds covered
}

// Measure sums up a run. Unlike New it accepts runs with very few collections.
func Measure(rec *trace.Recording) (Measurement, error) {
	if m, err := New(rec); err == nil {
		return Measurement{m.Recorded(), m.Window()}, nil
	}
	out := Measurement{Prediction: Prediction{Setting: Setting{rec.GOGC, rec.Limit}}}
	if len(rec.Cycles) == 0 {
		return out, ErrTooShort
	}
	for _, c := range rec.Cycles {
		out.Cycles++
		out.GCCPU += c.CPU()
		out.IdleCPU += c.Idle
		out.PeakHeap = max(out.PeakHeap, c.End)
		out.PeakAtGC = out.PeakHeap
	}
	if rec.Meta != nil {
		out.PeakRSS = float64(rec.Meta.PeakRSS)
		out.Window = rec.Meta.Wall - rec.Meta.Warmup
	}
	return out, nil
}

// Scale multiplies a duration.
func Scale(d time.Duration, f float64) time.Duration { return dur(d.Seconds() * f) }
