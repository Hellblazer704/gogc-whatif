// Package trace reads the text the Go runtime prints under
// GODEBUG=gctrace=1 and, when present, GODEBUG=gcpacertrace=1.
//
// gctrace alone is enough for a prediction, but it rounds every heap size down
// to a whole MiB. The pacer trace prints the same quantities in bytes, so when
// both are on the sizes are exact.
package trace

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const mib = 1 << 20

// HeapMinimum is the runtime's smallest heap goal at GOGC=100.
const HeapMinimum = 4 * mib

// GCOff is the GOGC value used for "off".
const GCOff = -1

// Cycle is one garbage collection. Sizes are in bytes.
type Cycle struct {
	Num    int
	At     time.Duration // start, since the process started
	Forced bool          // runtime.GC() or debug.FreeOSMemory()
	Procs  int

	Trigger float64 // heap when marking started
	End     float64 // heap when marking ended: the peak of this cycle
	Marked  float64 // what survived: the live heap
	Goal    float64 // size the pacer was aiming for
	Stacks  float64
	Globals float64

	MarkWall time.Duration
	Assist   time.Duration // CPU taken from allocating goroutines
	Dedic    time.Duration // CPU of dedicated and fractional workers
	Idle     time.Duration // CPU on cores that had nothing else to run
	Pause    time.Duration // stop-the-world time multiplied by GOMAXPROCS

	Exact   bool    // sizes come from the pacer trace, not from rounded MiB
	Runway  float64 // bytes the pacer wanted between trigger and goal, before clamping
	hasCons bool
}

// CPU is the total GC CPU time of the cycle, as the runtime counts it.
func (c Cycle) CPU() time.Duration { return c.Assist + c.Dedic + c.Idle + c.Pause }

// Recording is the GC history of one process.
type Recording struct {
	Cycles []Cycle
	GOGC   int  // setting in force; GCOff for off
	Known  bool // GOGC was given by the recorder rather than worked out

	Limit     int64 // GOMEMLIMIT in force, 0 for none
	OtherProc int   // cycles seen from other processes sharing the log
	Notes     []string
	Meta      *Meta
}

var (
	gcLine = regexp.MustCompile(`gc (\d+) @([\d.]+)s \d+%(?: \([^)]*\))?: ` +
		`([\d.e+-]+)\+([\d.e+-]+)\+([\d.e+-]+) ms clock, ` +
		`([\d.e-]+)\+([\d.e-]+)/([\d.e-]+)/([\d.e-]+)\+([\d.e-]+) ms cpu, ` +
		`(\d+)->(\d+)->(\d+) MB, (\d+) MB goal, ` +
		`(?:(\d+) MB stacks, (\d+) MB globals, )?(\d+) P( \(forced\))?`)
	pacerLine = regexp.MustCompile(`pacer: \d+% CPU \(\d+ exp\.\) for (\d+)\+(\d+)\+(\d+) B work \((\d+) B exp\.\) ` +
		`in (\d+) B -> (\d+) B \(∆goal (-?\d+), cons/mark ([\d.e+-]+)\)`)
)

type pacer struct {
	stack, globals, expected float64
	trigger, end, goal       float64
	consMark                 float64
}

// ErrNoCycles means the input held no GC lines at all.
var ErrNoCycles = errors.New("no gctrace lines found: start the program with GODEBUG=gctrace=1")

// IsGCLine reports whether a stderr line was printed by the GC tracer rather
// than by the program.
func IsGCLine(s string) bool {
	return strings.HasPrefix(s, "pacer: ") || gcLine.MatchString(s)
}

// Needed reports whether a GC line is one that Parse reads. The pacer also
// prints lines about sweeping and assist ratios, which only take up space.
func Needed(s string) bool {
	return !strings.HasPrefix(s, "pacer: ") || pacerLine.MatchString(s)
}

// Parse reads a log. Lines that are not GC lines are ignored, so a program's
// ordinary output, or a timestamp added in front by a log collector, is fine.
func Parse(r io.Reader) (*Recording, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	var streams [][]Cycle
	var pending []pacer
	var meta *Meta
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, metaPrefix) {
			m, err := parseMeta(line)
			if err != nil {
				return nil, err
			}
			meta = m
			continue
		}
		if m := pacerLine.FindStringSubmatch(line); m != nil {
			if p, ok := parsePacer(m); ok {
				pending = append(pending, p)
				if len(pending) > 8 {
					pending = pending[1:]
				}
			}
			continue
		}
		m := gcLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		c, ok := parseCycle(m)
		if !ok {
			continue
		}
		pending = attach(&c, pending)
		streams = assign(streams, c)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("reading log: %w", err)
	}
	if len(streams) == 0 {
		return nil, ErrNoCycles
	}

	// A program that starts other Go programs shares its log with them. Keep
	// the process that spent the most on GC.
	best, total := 0, 0
	for i, s := range streams {
		total += len(s)
		if cpuOf(s) > cpuOf(streams[best]) {
			best = i
		}
	}
	rec := &Recording{Cycles: streams[best], OtherProc: total - len(streams[best]), Meta: meta}
	if rec.OtherProc > 0 {
		rec.Notes = append(rec.Notes, fmt.Sprintf(
			"the log mixes %d processes (or restarts); using the one with the most GC work and ignoring %d cycles of the others",
			len(streams), rec.OtherProc))
	}
	if meta != nil {
		rec.GOGC, rec.Limit, rec.Known = meta.GOGC, meta.Limit, meta.GOGC != 0
	}
	rec.settle()
	return rec, nil
}

func cpuOf(cs []Cycle) (d time.Duration) {
	for _, c := range cs {
		d += c.CPU()
	}
	return d
}

// assign adds a cycle to the process it continues, or starts a new process.
func assign(streams [][]Cycle, c Cycle) [][]Cycle {
	for i := len(streams) - 1; i >= 0; i-- {
		last := streams[i][len(streams[i])-1]
		if c.Num > last.Num && c.Num <= last.Num+3 && c.At >= last.At {
			streams[i] = append(streams[i], c)
			return streams
		}
	}
	return append(streams, []Cycle{c})
}

// attach finds the pacer line that belongs to a cycle: the runtime prints it
// just before the gctrace line, and its sizes must round to the same MiB.
func attach(c *Cycle, pending []pacer) []pacer {
	for i := len(pending) - 1; i >= 0; i-- {
		p := pending[i]
		if math.Floor(p.trigger/mib) != math.Floor(c.Trigger/mib) || math.Floor(p.end/mib) != math.Floor(c.End/mib) {
			continue
		}
		c.Trigger, c.End, c.Goal = p.trigger, p.end, p.goal
		c.Stacks, c.Globals = p.stack, p.globals
		// The pacer wants the background workers, at 25% of the CPU, to finish
		// marking in the time the program allocates this many bytes.
		c.Runway = p.consMark * 3 * p.expected
		c.hasCons = p.consMark > 0
		c.Exact = true
		return pending[i+1:]
	}
	return pending
}

func parseCycle(m []string) (Cycle, bool) {
	var bad bool
	f := func(i int) float64 {
		if m[i] == "" {
			return 0
		}
		v, err := strconv.ParseFloat(m[i], 64)
		if err != nil || math.IsInf(v, 0) || v < 0 || v > 1e15 {
			bad = true
		}
		return v
	}
	ms := func(i int) time.Duration { return time.Duration(f(i) * float64(time.Millisecond)) }
	// Sizes are printed rounded down, so the middle of the MiB is the best guess.
	mb := func(i int) float64 {
		if m[i] == "" {
			return 0
		}
		return f(i)*mib + mib/2
	}
	num, err := strconv.Atoi(m[1])
	if err != nil {
		return Cycle{}, false
	}
	procs, err := strconv.Atoi(m[17])
	if err != nil || procs < 1 {
		return Cycle{}, false
	}
	c := Cycle{
		Num: num, At: time.Duration(f(2) * float64(time.Second)), Procs: procs,
		MarkWall: ms(4),
		Assist:   ms(7), Dedic: ms(8), Idle: ms(9), Pause: ms(6) + ms(10),
		Trigger: mb(11), End: mb(12), Marked: mb(13), Goal: mb(14),
		Stacks: f(15) * mib, Globals: f(16) * mib,
		Forced: m[18] != "",
	}
	return c, !bad
}

func parsePacer(m []string) (pacer, bool) {
	var v [9]float64
	for i := 1; i < len(m); i++ {
		x, err := strconv.ParseFloat(m[i], 64)
		if err != nil || math.IsNaN(x) || math.IsInf(x, 0) || math.Abs(x) > 1e18 {
			return pacer{}, false
		}
		v[i] = x
	}
	return pacer{stack: v[2], globals: v[3], expected: v[4], trigger: v[5], end: v[6], goal: v[6] - v[7], consMark: v[8]}, true
}

// settle works out what the log does not say directly: the GOGC in force and,
// where the pacer trace allows, the live heap in bytes.
func (r *Recording) settle() {
	seen, spread, ok := r.inferGOGC()
	switch {
	case !ok && !r.Known:
		r.GOGC = 100
		r.Notes = append(r.Notes, "could not work out the recorded GOGC from the log; assuming 100")
	case !r.Known:
		r.GOGC = seen
	case ok && r.Limit == 0 && spread < 0.1 && r.GOGC > 0 && math.Abs(float64(seen)/float64(r.GOGC)-1) > 0.15:
		if r.Meta != nil && r.Meta.Set {
			r.Notes = append(r.Notes, fmt.Sprintf(
				"GOGC=%d was set in the environment but the collector ran as if GOGC=%d: the program overrides it, so changing the environment will do nothing", r.GOGC, seen))
		} else {
			r.Notes = append(r.Notes, fmt.Sprintf("GOGC was not set and the collector ran as if GOGC=%d: the program chooses it itself", seen))
		}
		r.GOGC = seen
	}
	for i := range r.Cycles {
		c := &r.Cycles[i]
		if !c.hasCons {
			c.Runway = max(c.Goal-c.Trigger, 0)
		}
		if i+1 == len(r.Cycles) || r.GOGC <= 0 {
			continue
		}
		// The next goal was computed from this cycle's live heap, so it can be
		// solved for the exact number of bytes.
		next := r.Cycles[i+1]
		if !next.Exact || !c.Exact || next.Num != c.Num+1 {
			continue
		}
		g := float64(r.GOGC) / 100
		live := (next.Goal - (c.Stacks+c.Globals)*g) / (1 + g)
		if live >= c.Marked-mib/2 && live < c.Marked+mib/2 {
			c.Marked = live
		}
	}
}

// inferGOGC recovers the setting from how far above the live heap each goal was.
func (r *Recording) inferGOGC() (gogc int, spread float64, ok bool) {
	var xs []float64
	for i := 1; i < len(r.Cycles); i++ {
		p, c := r.Cycles[i-1], r.Cycles[i]
		if c.Num != p.Num+1 || p.Marked < 6*mib || c.Goal > 1e15 {
			continue
		}
		xs = append(xs, 100*(c.Goal-p.Marked)/(p.Marked+p.Stacks+p.Globals))
	}
	if len(xs) == 0 {
		return 0, 0, false
	}
	sort.Float64s(xs)
	mid := xs[len(xs)/2]
	if mid < 1 {
		return 0, 0, false
	}
	spread = (xs[len(xs)*3/4] - xs[len(xs)/4]) / mid
	// Settings are nearly always multiples of five; only snap when rounding of
	// the log can explain the difference.
	if n := math.Round(mid/5) * 5; n > 0 && math.Abs(n-mid)/mid < 0.03 {
		mid = n
	}
	return int(math.Round(mid)), spread, true
}

// After drops the cycles that started before t, to study a process that has
// already warmed up.
func (r *Recording) After(t time.Duration) *Recording {
	out := *r
	i := sort.Search(len(r.Cycles), func(i int) bool { return r.Cycles[i].At >= t })
	out.Cycles = r.Cycles[i:]
	return &out
}
