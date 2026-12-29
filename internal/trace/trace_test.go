package trace

import (
	"bytes"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func parseFile(t *testing.T, name string) *Recording {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rec, err := Parse(f)
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func TestReadsRealLogsOfEachFormat(t *testing.T) {
	for _, tc := range []struct {
		file   string
		cycles int
		gogc   int
		exact  bool
	}{
		{"go1.27-pacer.log", 30, 75, true},
		{"go1.27-gctrace.log", 30, 75, false},
		{"go1.24.log", 11, 100, false},
		{"go1.21.log", 11, 100, true},
	} {
		rec := parseFile(t, tc.file)
		if len(rec.Cycles) != tc.cycles {
			t.Errorf("%s: %d cycles, want %d", tc.file, len(rec.Cycles), tc.cycles)
		}
		if rec.GOGC != tc.gogc {
			t.Errorf("%s: GOGC %d, want %d", tc.file, rec.GOGC, tc.gogc)
		}
		if got := rec.Cycles[2].Exact; got != tc.exact {
			t.Errorf("%s: exact %v, want %v", tc.file, got, tc.exact)
		}
	}
}

// The pacer trace gives bytes, and gctrace the same sizes rounded down. The
// live heap is solved from the next goal, so it is the one worth checking.
func TestSolvedLiveHeapAgreesWithRoundedOne(t *testing.T) {
	exact, rounded := parseFile(t, "go1.27-pacer.log"), parseFile(t, "go1.27-gctrace.log")
	solved := 0
	for i, c := range exact.Cycles {
		r := rounded.Cycles[i]
		if math.Abs(c.Marked-r.Marked) > mib/2 {
			t.Errorf("cycle %d: live heap %.2f MiB, log says %.0f", c.Num, c.Marked/mib, math.Floor(r.Marked/mib))
		}
		if c.Marked != r.Marked {
			solved++
		}
	}
	if solved < len(exact.Cycles)/2 {
		t.Errorf("only %d of %d live heaps were solved exactly", solved, len(exact.Cycles))
	}
}

const line = "gc 7 @1.500s 2%: 0.1+20+0.05 ms clock, 0.4+1/20/10+0.2 ms cpu, 90->95->50 MB, 100 MB goal, 1 MB stacks, 2 MB globals, 4 P"

func TestFields(t *testing.T) {
	rec, err := Parse(strings.NewReader("2026-12-29T10:00:00Z app[1]: " + line + " (forced)\n"))
	if err != nil {
		t.Fatal(err)
	}
	c := rec.Cycles[0]
	if c.Num != 7 || !c.Forced || c.Procs != 4 || c.At != 1500*time.Millisecond {
		t.Errorf("got %+v", c)
	}
	if got, want := c.CPU(), 31600*time.Microsecond; got != want {
		t.Errorf("CPU %v, want %v", got, want)
	}
	if c.Stacks != mib || c.Globals != 2*mib || c.Marked != 50.5*mib {
		t.Errorf("sizes wrong: %+v", c)
	}
}

// Before Go 1.18 the line had no stack and global sizes. This one is written
// from the format in the documentation of package runtime at the time.
func TestOldFormat(t *testing.T) {
	rec, err := Parse(strings.NewReader("gc 3 @0.050s 2%: 0.02+1.5+0.01 ms clock, 0.1+0.5/1.0/0.3+0.05 ms cpu, 9->10->6 MB, 11 MB goal, 8 P\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c := rec.Cycles[0]; c.Procs != 8 || c.Goal != 11.5*mib || c.Globals != 0 {
		t.Errorf("got %+v", c)
	}
}

func TestSeparatesProcessesSharingALog(t *testing.T) {
	small := strings.NewReplacer("gc 7", "gc 1", "@1.500s", "@0.010s", "1/20/10", "0/1/0").Replace(line)
	next := strings.NewReplacer("gc 7", "gc 8", "@1.500s", "@1.900s").Replace(line)
	rec, err := Parse(strings.NewReader(line + "\n" + small + "\n" + next + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.Cycles) != 2 || rec.OtherProc != 1 || len(rec.Notes) == 0 {
		t.Errorf("cycles %d, others %d, notes %v", len(rec.Cycles), rec.OtherProc, rec.Notes)
	}
}

func TestReportsProgramsThatOverrideGOGC(t *testing.T) {
	b, err := os.ReadFile("testdata/go1.27-gctrace.log")
	if err != nil {
		t.Fatal(err)
	}
	for _, set := range []bool{true, false} {
		log := string(b) + Meta{GOGC: 200, Set: set, Wall: 30}.Line()
		rec, err := Parse(strings.NewReader(log))
		if err != nil {
			t.Fatal(err)
		}
		if rec.GOGC != 75 || len(rec.Notes) != 1 {
			t.Errorf("set=%v: GOGC %d, notes %v", set, rec.GOGC, rec.Notes)
		}
	}
}

func TestFillsInLostLines(t *testing.T) {
	later := strings.NewReplacer("gc 7", "gc 9", "@1.500s", "@2.500s").Replace(line)
	rec, err := Parse(strings.NewReader(line + "\ngc 8 @2.0my log line\n" + later + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.Cycles) != 3 || rec.Cycles[1].Num != 8 || rec.Cycles[1].At != 2*time.Second || len(rec.Notes) == 0 {
		t.Errorf("got %+v, notes %v", rec.Cycles, rec.Notes)
	}
}

func TestClassify(t *testing.T) {
	for s, want := range map[string][2]bool{
		line + "\n": {true, true},
		"pacer: sweep done at heap size 9MB; allocated 0MB during sweep; swept 1775 pages at 0.0005529674257014275 pages/byte\n": {true, false},
		"pacer: assist ratio=5.679148068642522 (scan 7 MB in 11->12 MB) workers=1+0\n":                                           {true, false},
		"pacer: sweep done at heap size from the program\n":                                                                      {false, false},
		"gc is a word people use\n": {false, false},
	} {
		if gc, needed := Classify(s); gc != want[0] || needed != want[1] {
			t.Errorf("%q: %v, %v", s, gc, needed)
		}
	}
}

func TestErrors(t *testing.T) {
	if _, err := Parse(strings.NewReader("hello\n")); !errors.Is(err, ErrNoCycles) {
		t.Errorf("no GC lines: %v", err)
	}
	for _, footer := range []string{"{", `{"wall_s":-1}`} {
		if _, err := Parse(strings.NewReader(line + "\n" + metaPrefix + footer + "\n")); err == nil {
			t.Errorf("footer %q was accepted", footer)
		}
	}
}

func TestAfter(t *testing.T) {
	rec := parseFile(t, "go1.27-pacer.log")
	cut := rec.After(5 * time.Second)
	if len(cut.Cycles) == 0 || len(cut.Cycles) >= len(rec.Cycles) || cut.Cycles[0].At < 5*time.Second {
		t.Errorf("kept %d of %d", len(cut.Cycles), len(rec.Cycles))
	}
}

func FuzzParse(f *testing.F) {
	for _, name := range []string{"go1.27-pacer.log", "go1.24.log"} {
		b, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b[:min(len(b), 2000)])
	}
	f.Add([]byte(line))
	f.Add([]byte(metaPrefix + `{"gogc":100}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		rec, err := Parse(bytes.NewReader(b))
		if err != nil {
			return
		}
		if len(rec.Cycles) == 0 {
			t.Fatal("no cycles and no error")
		}
		for _, c := range rec.Cycles {
			for _, v := range []float64{c.Trigger, c.End, c.Marked, c.Goal, c.Runway} {
				if math.IsNaN(v) || math.IsInf(v, 0) {
					t.Fatalf("bad size in %+v", c)
				}
			}
			if c.CPU() < 0 || c.Procs < 1 {
				t.Fatalf("bad cycle %+v", c)
			}
		}
	})
}
