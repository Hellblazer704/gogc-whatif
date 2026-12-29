package run

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Hellblazer704/gogc-whatif/internal/model"
	"github.com/Hellblazer704/gogc-whatif/internal/trace"
)

var sink [][]byte

type node struct {
	next *node
	data [1000]byte
}

// TestMain lets the test binary stand in for the program being recorded.
func TestMain(m *testing.M) {
	switch os.Getenv("RUN_TEST_AS") {
	case "":
		os.Exit(m.Run())
	case "alloc":
		// The oracle program: about 64 MiB live in small linked objects, 2 GiB
		// allocated in total, at a pace a collector can follow.
		live := make([]*node, 1<<16)
		for i := range live {
			live[i] = &node{}
		}
		fmt.Fprintln(os.Stderr, "from the program")
		for i := 0; i < 1<<20; i++ {
			n := &node{next: live[(i*7)%len(live)].next}
			for j := range n.data {
				n.data[j] = byte(i)
			}
			live[(i*31)%len(live)] = &node{data: n.data}
		}
		runtime.KeepAlive(live)
	case "serve":
		for {
			sink = append(sink[:0], make([]byte, 1<<20))
			time.Sleep(time.Millisecond)
		}
	case "quit":
	case "fail":
		os.Exit(3)
	}
}

func record(t *testing.T, as string, o Options) (string, error) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("RUN_TEST_AS", as)
	o.Args = []string{exe}
	b, err := Record(context.Background(), o)
	return string(b), err
}

func TestPredictsARealProgram(t *testing.T) {
	runAt := func(gogc int) *trace.Recording {
		var rest bytes.Buffer
		log, err := record(t, "alloc", Options{GOGC: gogc, Stderr: &rest})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(rest.String(), "from the program\n") {
			t.Errorf("the program's own stderr came out as %q", rest.String())
		}
		rec, err := trace.Parse(strings.NewReader(log))
		if err != nil {
			t.Fatal(err)
		}
		return rec
	}
	m, err := model.New(runAt(100))
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range []int{50, 200, 400} {
		rec := runAt(g)
		if rec.GOGC != g {
			t.Errorf("GOGC=%d was read back as %d", g, rec.GOGC)
		}
		got, want := m.Predict(model.Setting{GOGC: g}).Cycles, float64(len(rec.Cycles))
		// Counts, not CPU time: shared CI machines are too noisy for that.
		if math.Abs(got-want) > max(0.25*want, 2) {
			t.Errorf("GOGC=%d: predicted %.1f collections, counted %.0f", g, got, want)
		}
		if runtime.GOOS == "linux" && rec.Meta.PeakAnon < 64<<20 {
			t.Errorf("GOGC=%d: peak memory %d is less than the live heap", g, rec.Meta.PeakAnon)
		}
	}
}

func TestStopsAProgramThatDoesNotExit(t *testing.T) {
	start := time.Now()
	log, err := record(t, "serve", Options{For: 700 * time.Millisecond, Warmup: 200 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("took %v", took)
	}
	rec, err := trace.Parse(strings.NewReader(log))
	if err != nil {
		t.Fatal(err)
	}
	if rec.Meta.Warmup != 0.2 || rec.Meta.Wall < 0.6 {
		t.Errorf("footer %+v", rec.Meta)
	}
}

func TestLoadEndsTheRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	if _, err := record(t, "serve", Options{Load: "sleep 0.3"}); err != nil {
		t.Fatal(err)
	}
	if _, err := record(t, "serve", Options{Load: "exit 4"}); err == nil || !strings.Contains(err.Error(), "load command failed") {
		t.Errorf("a failing load command gave %v", err)
	}
}

func TestFailures(t *testing.T) {
	if _, err := record(t, "fail", Options{}); err == nil {
		t.Error("a failing program was accepted")
	}
	if _, err := Record(context.Background(), Options{}); err == nil {
		t.Error("an empty command was accepted")
	}
	if _, err := Record(context.Background(), Options{Args: []string{"/does/not/exist"}}); err == nil {
		t.Error("a missing program was accepted")
	}
	if _, err := record(t, "quit", Options{Warmup: time.Hour}); err == nil || !strings.Contains(err.Error(), "warm-up") {
		t.Errorf("ending inside the warm-up gave %v", err)
	}
	t.Setenv("GOMEMLIMIT", "2GB")
	if _, err := record(t, "quit", Options{}); err == nil {
		t.Error("a GOMEMLIMIT that Go refuses was accepted")
	}
}

func TestKeepsGODEBUG(t *testing.T) {
	e := newEnv([]string{"A=1", "GODEBUG=x=1", "B=c=d"})
	e.addDebug("gctrace=1")
	if got := strings.Join(e.list(), " "); got != "A=1 GODEBUG=x=1,gctrace=1 B=c=d" {
		t.Errorf("got %q", got)
	}
}
