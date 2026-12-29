// Command gogc-whatif predicts what other GOGC and GOMEMLIMIT settings would do
// to a Go program, from a recording of the program running at its current one.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"github.com/Hellblazer704/gogc-whatif/internal/model"
	"github.com/Hellblazer704/gogc-whatif/internal/report"
	"github.com/Hellblazer704/gogc-whatif/internal/run"
	"github.com/Hellblazer704/gogc-whatif/internal/trace"
	"github.com/Hellblazer704/gogc-whatif/internal/units"
)

const usage = `gogc-whatif predicts what other GOGC and GOMEMLIMIT settings would do to a Go program.

  gogc-whatif record -o app.gclog [-for 2m] -- ./app args   run a program and record it
  gogc-whatif predict app.gclog                             predict other settings
  gogc-whatif validate -- ./app args                        predict, then rerun to check
  gogc-whatif compare app.gclog other.gclog...              check against logs you already have

predict and compare also read the stderr of any program started with
GODEBUG=gctrace=1,gcpacertrace=1, or with gctrace=1 alone. Use - for stdin.

Run "gogc-whatif COMMAND -h" for the flags of a command.
`

// errUsage marks mistakes on the command line, which exit with status 2.
var errUsage = errors.New("usage")

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := cli(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	switch {
	case err == nil || errors.Is(err, flag.ErrHelp):
	case errors.Is(err, errUsage):
		fmt.Fprintln(os.Stderr, "gogc-whatif:", strings.TrimPrefix(err.Error(), "usage: "))
		os.Exit(2)
	default:
		fmt.Fprintln(os.Stderr, "gogc-whatif:", err)
		os.Exit(1)
	}
}

func cli(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer) error {
	if len(args) == 0 {
		fmt.Fprint(errOut, usage)
		return flag.ErrHelp
	}
	switch args[0] {
	case "record":
		return record(ctx, args[1:], out, errOut)
	case "predict":
		return predict(args[1:], in, out, errOut)
	case "validate":
		return validate(ctx, args[1:], out, errOut)
	case "compare":
		return compare(args[1:], in, out, errOut)
	case "version", "-version", "--version":
		fmt.Fprintln(out, version())
		return nil
	case "help", "-h", "-help", "--help":
		fmt.Fprint(out, usage)
		return nil
	}
	return fmt.Errorf("%w: unknown command %q; run gogc-whatif help", errUsage, args[0])
}

func version() string {
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" {
		return bi.Main.Version
	}
	return "unknown"
}

// settings are the flags that choose what to predict.
type settings struct {
	gogc, limit string
	maxRSS      string
	json        bool
	html        string
	from        int
}

func (s *settings) flags(fs *flag.FlagSet, gogc string) {
	fs.StringVar(&s.gogc, "gogc", gogc, "comma-separated GOGC values; off is allowed with -limit")
	fs.StringVar(&s.limit, "limit", "", "comma-separated GOMEMLIMIT values, such as 512MiB,1GiB; each is combined with every GOGC")
	fs.BoolVar(&s.json, "json", false, "print JSON")
}

func (s *settings) list() ([]model.Setting, error) {
	var gs []int
	for _, x := range strings.Split(s.gogc, ",") {
		g, err := units.ParseGOGC(strings.TrimSpace(x))
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errUsage, err)
		}
		gs = append(gs, g)
	}
	limits := []int64{0}
	if s.limit != "" {
		limits = nil
		for _, x := range strings.Split(s.limit, ",") {
			l, err := units.ParseBytes(strings.TrimSpace(x))
			if err != nil {
				return nil, fmt.Errorf("%w: %v", errUsage, err)
			}
			limits = append(limits, l)
		}
	}
	var out []model.Setting
	for _, l := range limits {
		for _, g := range gs {
			if g < 0 && l == 0 {
				return nil, fmt.Errorf("%w: GOGC=off without a memory limit never collects; add -limit", errUsage)
			}
			out = append(out, model.Setting{GOGC: g, Limit: l})
		}
	}
	return out, nil
}

// runFlags are the flags that say how to run the program.
type runFlags struct {
	dur, ready, warmup time.Duration
	load               string
	quiet              bool
}

func (r *runFlags) flags(fs *flag.FlagSet) {
	fs.DurationVar(&r.dur, "for", 0, "stop the program after this long (default: wait until it exits)")
	fs.StringVar(&r.load, "load", "", "shell command that puts load on the program; the program is stopped when it ends")
	fs.DurationVar(&r.ready, "ready", 2*time.Second, "how long to wait before starting -load")
	fs.DurationVar(&r.warmup, "warmup", 0, "leave this much of the start out, to study a warm process")
	fs.BoolVar(&r.quiet, "quiet", false, "hide the program's own output")
}

func (r *runFlags) options(args []string, out, errOut io.Writer) run.Options {
	o := run.Options{Args: args, For: r.dur, Load: r.load, Ready: r.ready, Warmup: r.warmup, Stdout: out, Stderr: errOut}
	if r.quiet {
		o.Stdout, o.Stderr = nil, nil
	}
	return o
}

func newFlags(name, args string, errOut io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.Usage = func() {
		fmt.Fprintf(errOut, "usage: gogc-whatif %s [flags] %s\n\n", name, args)
		fs.PrintDefaults()
	}
	return fs
}

func parse(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return fmt.Errorf("%w: %v", errUsage, err)
	}
	return nil
}

func record(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := newFlags("record", "-- COMMAND [ARGS]", errOut)
	var r runFlags
	r.flags(fs)
	file := fs.String("o", "app.gclog", "file to write")
	if err := parse(fs, args); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return fmt.Errorf("%w: no command given; put it after --", errUsage)
	}
	log, err := run.Record(ctx, r.options(fs.Args(), out, errOut))
	if err != nil {
		return err
	}
	if err := os.WriteFile(*file, log, 0o644); err != nil {
		return err
	}
	rec, err := trace.Parse(strings.NewReader(string(log)))
	if err != nil {
		return err
	}
	fmt.Fprintf(errOut, "gogc-whatif: recorded %d collections in %s; next: gogc-whatif predict %s\n", len(rec.Cycles), *file, *file)
	return nil
}

func open(name string, in io.Reader) (*trace.Recording, error) {
	if name != "-" {
		f, err := os.Open(name)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		in = f
	}
	rec, err := trace.Parse(in)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if rec.Meta != nil && rec.Meta.Warmup > 0 {
		rec = rec.After(time.Duration(rec.Meta.Warmup * float64(time.Second)))
	}
	return rec, nil
}

func build(name string, in io.Reader, from int, skip time.Duration) (*model.Model, *trace.Recording, error) {
	rec, err := open(name, in)
	if err != nil {
		return nil, nil, err
	}
	if from != 0 {
		rec.GOGC = from
	}
	if skip > 0 {
		rec = rec.After(skip)
	}
	m, err := model.New(rec)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", name, err)
	}
	return m, rec, nil
}

func predict(args []string, in io.Reader, out, errOut io.Writer) error {
	fs := newFlags("predict", "RECORDING", errOut)
	var s settings
	s.flags(fs, "50,75,100,150,200,300,400,800")
	fs.StringVar(&s.maxRSS, "max-rss", "", "memory the program may use, such as 2GiB; suggests the cheapest setting that fits")
	fs.StringVar(&s.html, "html", "", "also write a chart to this file")
	fs.IntVar(&s.from, "recorded-gogc", 0, "GOGC during the recording, if the log does not show it")
	skip := fs.Duration("skip", 0, "ignore this much of the start of the recording")
	if err := parse(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("%w: predict needs one recording, or - for stdin", errUsage)
	}
	list, err := s.list()
	if err != nil {
		return err
	}
	var budget int64
	if s.maxRSS != "" {
		if budget, err = units.ParseBytes(s.maxRSS); err != nil {
			return fmt.Errorf("%w: %v", errUsage, err)
		}
	}
	m, rec, err := build(fs.Arg(0), in, s.from, *skip)
	if err != nil {
		return err
	}
	p := report.NewPrediction(m, rec, list)
	if budget > 0 {
		p.Suggest(m, budget)
	}
	if s.html != "" {
		f, err := os.Create(s.html)
		if err != nil {
			return err
		}
		if err := errors.Join(p.HTML(f), f.Close()); err != nil {
			return err
		}
	}
	if s.json {
		return p.JSON(out)
	}
	return p.Text(out)
}

func compare(args []string, in io.Reader, out, errOut io.Writer) error {
	fs := newFlags("compare", "RECORDING OTHER...", errOut)
	asJSON := fs.Bool("json", false, "print JSON")
	if err := parse(fs, args); err != nil {
		return err
	}
	if fs.NArg() < 2 {
		return fmt.Errorf("%w: compare needs a recording and at least one log of another setting", errUsage)
	}
	return check(fs.Arg(0), fs.Args()[1:], in, out, *asJSON)
}

func check(base string, others []string, in io.Reader, out io.Writer, asJSON bool) error {
	m, rec, err := build(base, in, 0, 0)
	if err != nil {
		return err
	}
	c := report.NewComparison(m, rec)
	for _, name := range others {
		other, err := open(name, in)
		if err != nil {
			return err
		}
		if err := c.Add(m, other); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	if asJSON {
		return c.JSON(out)
	}
	return c.Text(out)
}

func validate(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := newFlags("validate", "-- COMMAND [ARGS]", errOut)
	var (
		r runFlags
		s settings
	)
	r.flags(fs)
	s.flags(fs, "50,200,400")
	runs := fs.Int("runs", 1, "runs of each setting")
	keep := fs.String("keep", "", "directory to keep the logs in")
	if err := parse(fs, args); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return fmt.Errorf("%w: no command given; put it after --", errUsage)
	}
	if *runs < 1 {
		return fmt.Errorf("%w: -runs must be at least 1", errUsage)
	}
	list, err := s.list()
	if err != nil {
		return err
	}
	dir := *keep
	if dir == "" {
		if dir, err = os.MkdirTemp("", "gogc-whatif"); err != nil {
			return err
		}
		defer os.RemoveAll(dir)
	} else if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	one := func(name string, set model.Setting) (string, error) {
		fmt.Fprintf(errOut, "gogc-whatif: running %s\n", name)
		o := r.options(fs.Args(), errOut, errOut)
		o.GOGC, o.Limit = set.GOGC, set.Limit
		log, err := run.Record(ctx, o)
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			return "", err
		}
		file := filepath.Join(dir, name+".gclog")
		return file, os.WriteFile(file, log, 0o644)
	}
	base, err := one("recording", model.Setting{})
	if err != nil {
		return err
	}
	var others []string
	for n := 1; n <= *runs; n++ {
		for _, set := range list {
			name := "gogc-" + units.GOGC(set.GOGC)
			if set.Limit > 0 {
				name += "-limit-" + units.Limit(set.Limit)
			} else {
				set.Limit = -1
			}
			file, err := one(fmt.Sprintf("%s-run%d", name, n), set)
			if err != nil {
				return err
			}
			others = append(others, file)
		}
	}
	return check(base, others, nil, out, s.json)
}
