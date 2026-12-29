# gogc-whatif

**What would `GOGC=200` save you, and what would it cost in memory?** Record a Go program once at
its current setting. Get GC CPU, peak heap and memory use at every other `GOGC` and `GOMEMLIMIT`,
then check the answer against real runs.

![Predicted GC CPU and memory for Prometheus as lines, with 15 real runs as dots close to them](docs/prometheus.svg)

```sh
go install github.com/Hellblazer704/gogc-whatif@latest
```

## The problem

`GOGC` trades CPU for memory, and most Go services run at the default because nobody knows what
the trade is *for them*. The [GC guide](https://go.dev/doc/gc-guide) gives the formula. Turning it
into "we would save 4% CPU for 200 MiB" means trying settings in production one at a time.
`GOMEMLIMIT` is worse to guess: a little too low, and the collector runs constantly.

It matters because the numbers can be large. staticcheck, on the
Prometheus source, spent 9.8 of its 49.5 CPU seconds on garbage collection at the default setting, and 0.8 to 1.0 at `GOGC=800`, for
about 750 MiB more memory. And a limit can
do the opposite of what it says. Prometheus peaked at 323 MiB with no limit. With
`GOMEMLIMIT=150MiB` it peaked at **618 and 678 MiB** in two runs, and used about six times the GC CPU.
This tool answers `thrashing` for that setting before you try it.

## Quick start

```sh
gogc-whatif record -o app.gclog -for 2m -- ./yourservice -flags
gogc-whatif predict -max-rss 1GiB app.gclog
```

Real output, for Prometheus:

```
Recorded 19.8s at GOGC=75: 43 collections, 2s of GC CPU (6.4% of the program's 31.3s)

Predicted for the same work:

  GOGC  GOMEMLIMIT  GC CPU             range  vs now  GC share  collections  peak heap  peak RSS
    50         off    3.1s    2.85s to 3.32s    +55%      9.6%           67    176 MiB   272 MiB
    75         off   1.98s     1.8s to 2.17s     -1%      6.3%           43    203 MiB   299 MiB <- now
   100         off   1.42s    1.29s to 1.57s    -29%      4.6%           31    230 MiB   326 MiB
   150         off  0.909s       0.82s to 1s    -54%      3.0%           20    269 MiB   365 MiB
   200         off  0.657s   0.602s to 0.72s    -67%      2.2%           14    323 MiB   419 MiB
   300         off  0.422s  0.399s to 0.475s    -79%      1.4%          9.4    436 MiB   532 MiB
   400         off  0.314s    0.3s to 0.332s    -84%      1.1%          7.0    546 MiB   642 MiB
   800         off  0.163s  0.147s to 0.172s    -92%      0.6%          3.5    929 MiB  1.00 GiB

Suggestion: GOGC=375 GOMEMLIMIT=921MiB: predicted peak RSS 616 MiB of 1.00 GiB, GC CPU -83%

Note: GOGC was not set and the collector ran as if GOGC=75: the program chooses it itself.
Note: rows with fewer than 10 collections can be off by a whole collection.
```

Then prove it. `validate` runs the program again at each setting and prints the errors:

```sh
gogc-whatif validate -gogc 50,200,400 -load './send-load.sh' -- ./yourservice -flags
```

### Without the recorder

Any Go program can write the log itself, so nothing needs to be installed in production:

```sh
GODEBUG=gctrace=1,gcpacertrace=1 ./yourservice 2> app.log
gogc-whatif predict app.log
```

Timestamps added by a log collector, and the program's own output, are skipped. Such a log has no
memory measurement, so predictions cover the heap but not the resident set.

## Commands

| Command | What it does |
|---|---|
| `record -- CMD` | Runs a program and records it. `-for` stops it, `-load` runs a load generator beside it, `-warmup 30s` leaves the start out |
| `predict LOG` | Predicts other settings. `-gogc 50,100,off`, `-limit 512MiB,1GiB`, `-max-rss 2GiB` for a suggestion, `-html chart.html`, `-json` |
| `validate -- CMD` | Records, predicts, then reruns the program at each setting to compare. `-runs 3`, `-keep DIR` |
| `compare LOG OTHER...` | The same comparison with logs you already have, such as from a canary |

`predict -json` prints one object with `recorded`, `predictions` and `notes`. Sizes are in bytes and times
in seconds. A row with `"thrashing": true` has no numbers.

## How accurate is it?

Ten programs were recorded once each at the setting they start with, then run three times at each of five other
settings (`GOGC` 25, 50, 200, 400 and 800). Nine of the ten are other people's programs; stepsvc is a small cache written for this test, whose load changes. "caddy-1cpu" is an extra run of Caddy, described below. Each
cell is the **mean error, with the worst run in brackets**. The rule of thumb is the simplest
alternative: GC CPU goes with 1/GOGC, and heap with 1 + GOGC/100.

| Program | Recorded at GOGC | Runs | GC CPU | GC CPU, rule of thumb | Peak RSS | Peak RSS, rule of thumb |
|---|---:|---:|---:|---:|---:|---:|
| caddy-1cpu | 100 | 6 | 9% (17%) | 7% (12%) | 1% (1%) | 1% (1%) |
| caddy | 100 | 15 | 13% (36%) | 29% (51%) | 5% (10%) | 4% (12%) |
| esbuild | 100 | 15 | 15% (52%) | 17% (36%) | 14% (26%) | 76% (235%) |
| etcd | 100 | 15 | 14% (31%) | 7% (18%) | 1% (4%) | 2% (4%) |
| hugo | 100 | 15 | 20% (34%) | 26% (53%) | 5% (17%) | 63% (210%) |
| otelcol | 100 | 15 | 10% (32%) | 16% (32%) | 6% (15%) | 3% (13%) |
| prometheus | 75 | 15 | 9% (20%) | 11% (38%) | 9% (18%) | 8% (18%) |
| restic | 50 | 15 | 12% (29%) | 18% (50%) | 4% (8%) | 12% (22%) |
| staticcheck | 100 | 15 | 19% (41%) | 26% (56%) | 9% (27%) | 27% (56%) |
| stepsvc | 100 | 15 | 15% (46%) | 32% (64%) | 8% (15%) | 71% (214%) |
| victoria-metrics | 30 | 15 | 9% (32%) | 12% (41%) | 6% (14%) | 10% (39%) |

What to take from it:

- **Memory is the strong part.** Averaged over the rows, peak RSS is off by 6% (rule of thumb 25%). The rule's average
  comes mostly from esbuild, hugo and stepsvc. The medians are closer: 6% against 10%.
- **GC CPU is a rougher guide.** It is off by 13% on average (rule of thumb 18%) and by up to 52% in a single run. On the
  four new programs below, it was no better than the rule. Settings are often 8 times apart, so this is
  enough to choose one, not to forecast a bill.
- **For a steady service the rule of thumb is often good enough.** For etcd its GC CPU error is 7%, against 14% here.
  On peak RSS it beats this tool for caddy, otelcol and prometheus, and is within a point for etcd and caddy-1cpu.
  If your live heap is constant and you want no memory limit, you may not need this tool.
- **It earns its place on memory when the heap is not steady**: batch jobs (hugo, esbuild, staticcheck, restic), a
  service whose load changes (stepsvc), small heaps, and on memory limits, which the rule says nothing about.
- restic and otelcol were first run after the model was finished. The others were used, or at least looked at, while it
  was built.
- The range printed next to each prediction shows how much the timing of collections matters. It is not a
  confidence interval: 94 of 156 measurements fell inside.

### A second check on new programs

After the model was finished, four more programs were recorded and run twice at each of the same five settings. Nothing was
tuned afterwards.

| Program | GC CPU | GC CPU, rule of thumb | Peak RSS | Peak RSS, rule of thumb |
|---|---:|---:|---:|---:|
| CoreDNS | 16% (44%) | 13% (34%) | 3% (10%) | 1% (4%) |
| gitleaks | 18% (53%) | 14% (37%) | 9% (16%) | 27% (91%) |
| gopls stats | 14% (25%) | 38% (75%) | 28% (49%) | 84% (236%) |
| log-analysis job, first recording | 27% (68%) | 18% (42%) | 23% (65%) | 59% (127%) |
| log-analysis job, second recording | 42% (103%) | 18% (40%) | 18% (96%) | 62% (172%) |

- **GC CPU was no better than the rule of thumb: 21% each**, counting the log-analysis job once. gopls is the only one
  where this tool won.
- **Peak RSS was off by 15%, against 43%.** CoreDNS, the steady service, is again the one where the rule was better.
- **GC CPU at `GOGC=25` came out 40% to 55% too high** in four of the five recordings. In the first table the error at that
  setting goes both ways, from 33% too low for caddy to 26% too high for etcd. Treat that row as rough.
- **Short recordings do not work.** A gitleaks run with only 5 collections gave GC CPU up to 384% too high. The tool warns about
  this.

### Memory limits

`GOGC=off` with four limits each. "Too tight" counts runs where the prediction was `thrashing`.

| Program | Limits | Runs | GC CPU | Peak RSS | Too tight |
|---|---|---:|---:|---:|---|
| prometheus | 400, 250, 200, 150 MiB | 8 | 18% (35%) | 3% (4%) | both runs at 150 MiB |
| staticcheck | 1024, 500, 300, 200 MiB | 12 | 22% (47%) | 2% (5%) | all three runs at 200 MiB |
| caddy | 120, 60, 45, 30 MiB | 8 | 17% (43%) | 1% (2%) | none |

In the runs marked thrashing, Prometheus used four times its limit or more, and staticcheck about 60 MiB over its limit. For staticcheck the answer is on the cautious side: its live heap only touches the limit
briefly, and the run finished with 1.2 to 1.5 times the GC CPU of the default setting.

**Conditions:** one 4-core cloud VM (Intel Xeon, 2.10 GHz, 15 GB of memory), Linux, all programs built with Go 1.27.5,
load generated on the same machine at a fixed rate, 2026-12-29. "caddy-1cpu" ran in a cgroup limited to one
CPU, load generator included, with two runs at three settings. The conditions above are for the first and third tables; the second was also run on 4 cores. Services were recorded after 5 to 8 seconds of warm-up. Program
versions are in [bench/setup.sh](bench/setup.sh), and every log behind these tables is in
[docs/benchmarks](docs/benchmarks): `bench/compare.sh docs/benchmarks/gogc` recomputes the
first table in a second, and `docs/benchmarks/second-check` the second.

## How it works

```mermaid
flowchart LR
  P[Go program<br>GODEBUG=gctrace=1,gcpacertrace=1] -->|stderr| T[trace<br>parse, solve for live heap and GOGC]
  R["/proc: resident memory"] --> T
  T --> M[model<br>live heap, GC cost and floating garbage<br>as functions of bytes allocated]
  M --> S[replay the pacer<br>at another GOGC or GOMEMLIMIT]
  S --> O[table, JSON, HTML]
  S --> V[validate: rerun and compare]
```

The replay does not run on seconds. It runs on **bytes allocated**: a program doing the same work
allocates the same bytes whatever the collector does, so only the places where collections
happen move. Three effects turned out to matter as much as the textbook formula:

- **Floating garbage.** Objects allocated during marking survive that collection. So the "live heap" in
  a GC log depends on the setting it was recorded at. For staticcheck at `GOGC=200`, about 40% of it is this.
- **Assists hide demand.** At a low `GOGC` the runtime slows allocation down, so the recording
  understates what a high `GOGC` would let through. The CPU split in the log is enough to undo it.
- **Programs choose their own `GOGC`.** Prometheus runs at 75, restic at 50, VictoriaMetrics at 30, and esbuild
  turns GC off for a single entry point. The tool works out the real value from the log and tells you when the
  environment variable is being ignored.

[docs/how-it-works.md](docs/how-it-works.md) walks through the design and the code, and
[docs/lessons.md](docs/lessons.md) tells what went wrong on the way.

**Stack:** Go, standard library only.

## Trade-offs

- **Reading the runtime's trace, not importing a package.** It works on any binary without a
  rebuild. The price is a text format that can change between Go versions. Parsing is tested on logs from Go
  1.21, 1.24 and 1.27.
- **A replay, not a formula.** More code than the rule of thumb, and it handles growth, limits and small heaps.
- **"Thrashing" instead of a number.** Once the runtime's CPU limiter steps in, the heap grows past the limit in ways the
  log cannot predict. A number there would be invented.

## Known limitations

- **Latency is not predicted.** GC affects p99 through assists, pauses and lost cores at the wrong moment, and none of
  that is in a per-collection log.
- Only GC CPU is predicted. A different `GOGC` also changes sweeping, cache misses and allocation speed, which land in the
  program's own CPU time.
- One effect cannot be read from a single recording: how much heap each collection wastes on fresh spans and emptied
  `sync.Pool`s. It varied by program from 0.16 to 0.39 MiB per core. The replays try a range. It matters
  when collections are only a few MiB apart, and causes most of the error for Caddy at `GOGC=25`.
- **A recording with few collections can be several times off.** One with 5 collections predicted up to 4.8 times the real GC
  CPU. Record at least 20. esbuild's recording had 10.
- GC CPU at very low settings such as `GOGC=25` is often predicted too high, by about half on some programs.
- If the program sizes its caches by available memory, or its load follows its speed, the work changes with
  the setting, and the prediction does not know.
- Measured on Linux x86-64 with up to 4 cores. Nothing larger was tested. Memory is only measured on Linux.

## Related tools

[gcscope](https://github.com/timur-developer/gcscope) shows a live view of the collector,
[gctuner](https://github.com/fangwentong/gogctuner) changes `GOGC` while the program runs,
[automemlimit](https://github.com/KimMachineGun/automemlimit) sets `GOMEMLIMIT` from the container, and
[gc_knobs](https://github.com/MikeMitchellWebDev/gc_knobs) is a playground for both settings. I looked for a tool that predicts
from a program's own recording and checks itself, and did not find one. If you know of one, please open an issue.

## Development

```sh
go test ./...          # includes a real program, recorded and predicted
bench/setup.sh         # builds the benchmark programs
bench/run.sh restic /tmp/restic 3
```

Tests cover the parser (real logs from three Go versions, fuzzing), the model (cases with an exact answer, more `GOGC` never meaning
more collections, limits, fuzzing), the recorder, and the command line.

**Next:** reading Prometheus `go_*` metrics for services whose stderr is out of reach, and measuring the per-collection
waste from two recordings.

MIT licence. Reports of predictions that did not match are the most useful contribution: see [CONTRIBUTING.md](CONTRIBUTING.md).
