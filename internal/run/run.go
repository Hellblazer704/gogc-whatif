// Package run starts a program with the GC tracer on and records it.
package run

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/Hellblazer704/gogc-whatif/internal/trace"
	"github.com/Hellblazer704/gogc-whatif/internal/units"
)

// Options says what to run and for how long.
type Options struct {
	Args   []string
	GOGC   int           // trace.GCOff for off; 0 leaves the environment alone
	Limit  int64         // 0 leaves the environment alone; <0 turns the limit off
	For    time.Duration // stop the program after this long; 0 waits for it to exit
	Load   string        // shell command run beside the program; the program is stopped when it ends
	Ready  time.Duration // wait before starting Load
	Warmup time.Duration // leave this much of the start out of the recording
	Stdout io.Writer
	Stderr io.Writer // the program's stderr, without the GC lines
}

const (
	sampleEvery = 20 * time.Millisecond
	graceTime   = 15 * time.Second
)

// Record runs the program and returns its log: GC lines plus a footer.
func Record(ctx context.Context, o Options) ([]byte, error) {
	if len(o.Args) == 0 {
		return nil, errors.New("no command given: put it after --")
	}
	cmd := exec.Command(o.Args[0], o.Args[1:]...)
	env := newEnv(os.Environ())
	env.addDebug("gctrace=1")
	env.addDebug("gcpacertrace=1")
	if o.GOGC != 0 {
		env.set("GOGC", units.GOGC(o.GOGC))
	}
	if o.Limit > 0 {
		env.set("GOMEMLIMIT", units.Limit(o.Limit))
	} else if o.Limit < 0 {
		env.set("GOMEMLIMIT", "off")
	}
	cmd.Env = env.list()
	meta, err := env.meta()
	if err != nil {
		return nil, err
	}
	cmd.Stdin = os.Stdin
	cmd.Stdout = o.Stdout
	ownGroup(cmd)
	// An os.Pipe of our own, not StderrPipe: Wait must not cut off lines that
	// are still in flight.
	pr, pw, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer pr.Close()
	cmd.Stderr = pw
	start := time.Now()
	if err := cmd.Start(); err != nil {
		pw.Close()
		return nil, fmt.Errorf("starting %s: %w", o.Args[0], err)
	}
	pw.Close()

	var log bytes.Buffer
	read := make(chan struct{})
	go func() {
		defer close(read)
		filter(pr, &log, o.Stderr)
	}()

	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	stop, cancel := context.WithCancel(ctx)
	defer cancel()
	if o.For > 0 {
		stop, cancel = context.WithTimeout(stop, o.For)
		defer cancel()
	}
	loadErr := make(chan error, 1)
	if o.Load != "" {
		go func() { loadErr <- runLoad(stop, o) }()
	}

	seen := newWatch()
	warmed := o.Warmup == 0
	tick := time.NewTicker(sampleEvery)
	defer tick.Stop()
	var waitErr, lerr error
	stopped := false
wait:
	for {
		select {
		case waitErr = <-exited:
			break wait
		case <-tick.C:
			if !warmed && time.Since(start) >= o.Warmup {
				warmed = true
				seen.restart()
			}
			seen.sample(cmd.Process.Pid)
			continue
		case lerr = <-loadErr:
		case <-stop.Done():
		}
		stopped = true
		// The work is over here: what shutdown costs is not part of it.
		meta.Wall = time.Since(start).Seconds()
		seen.sample(cmd.Process.Pid)
		waitErr = terminate(cmd, exited)
		break
	}
	if !stopped {
		meta.Wall = time.Since(start).Seconds()
	}
	// Something the program left behind may hold the pipe open.
	select {
	case <-read:
	case <-time.After(2 * time.Second):
		pr.Close()
		<-read
	}
	if lerr != nil {
		return nil, fmt.Errorf("load command failed: %w", lerr)
	}
	if err := ctx.Err(); err != nil && o.For == 0 && o.Load == "" {
		waitErr = nil // the user pressed ctrl-C to end the recording
	}
	if waitErr != nil && !stopped {
		return nil, fmt.Errorf("%s failed: %w", o.Args[0], waitErr)
	}
	if !warmed {
		return nil, fmt.Errorf("the program ended after %.1fs, inside the %s warm-up", meta.Wall, o.Warmup)
	}
	if u, ok := seen.main(); ok {
		meta.CPU, meta.PeakRSS, meta.PeakAnon = u.cpu-u.before, u.rss, u.anon
	} else if ps := cmd.ProcessState; o.Warmup == 0 {
		meta.CPU = (ps.UserTime() + ps.SystemTime()).Seconds()
	}
	meta.Warmup = o.Warmup.Seconds()
	log.WriteString(meta.Line())
	return log.Bytes(), nil
}

func terminate(cmd *exec.Cmd, exited <-chan error) error {
	askToStop(cmd)
	select {
	case err := <-exited:
		return err
	case <-time.After(graceTime):
		kill(cmd)
		return <-exited
	}
}

func runLoad(ctx context.Context, o Options) error {
	select {
	case <-time.After(o.Ready):
	case <-ctx.Done():
		return nil
	}
	c := shell(ctx, o.Load)
	c.Stdout, c.Stderr = o.Stderr, o.Stderr
	err := c.Run()
	if ctx.Err() != nil {
		return nil
	}
	return err
}

// filter splits the program's stderr into GC lines and everything else.
func filter(r io.Reader, log io.Writer, rest io.Writer) {
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		line, err := br.ReadString('\n')
		if line != "" {
			if gc, needed := trace.Classify(line); gc {
				if needed {
					io.WriteString(log, line)
				}
			} else if rest != nil {
				io.WriteString(rest, line)
			}
		}
		if err != nil {
			return
		}
	}
}

// usage is what one process was seen to use.
type usage struct {
	rss, anon   int64   // highest readings, bytes
	cpu, before float64 // seconds in total, and before the recording window
}

// watch follows a process and everything it starts.
type watch struct{ procs map[int]*usage }

func newWatch() *watch { return &watch{procs: map[int]*usage{}} }

// restart forgets what was used so far, at the end of the warm-up.
func (w *watch) restart() {
	for _, p := range w.procs {
		*p = usage{cpu: p.cpu, before: p.cpu}
	}
}

// main picks the process that used the most CPU. The command may be a wrapper
// script, and the program may start helpers that need more memory than it does:
// staticcheck runs the compiler.
func (w *watch) main() (best usage, ok bool) {
	for _, p := range w.procs {
		if p.rss > 0 && (!ok || p.cpu-p.before > best.cpu-best.before) {
			best, ok = *p, true
		}
	}
	return best, ok
}

type environment struct {
	vars map[string]string
	keys []string
}

func newEnv(list []string) *environment {
	e := &environment{vars: map[string]string{}}
	for _, kv := range list {
		k, v, _ := strings.Cut(kv, "=")
		e.set(k, v)
	}
	return e
}

func (e *environment) set(k, v string) {
	if _, ok := e.vars[k]; !ok {
		e.keys = append(e.keys, k)
	}
	e.vars[k] = v
}

func (e *environment) addDebug(kv string) {
	if old := e.vars["GODEBUG"]; old != "" {
		kv = old + "," + kv
	}
	e.set("GODEBUG", kv)
}

func (e *environment) list() []string {
	out := make([]string, len(e.keys))
	for i, k := range e.keys {
		out[i] = k + "=" + e.vars[k]
	}
	return out
}

// meta reads the settings the program will start with.
func (e *environment) meta() (trace.Meta, error) {
	m := trace.Meta{GOGC: 100}
	if v := e.vars["GOGC"]; v != "" {
		g, err := units.ParseGOGC(v)
		if err != nil {
			return m, err
		}
		m.GOGC, m.Set = g, true
	}
	if v := e.vars["GOMEMLIMIT"]; v != "" {
		l, err := units.ParseBytes(v)
		if err != nil {
			return m, err
		}
		m.Limit = l
	}
	return m, nil
}
