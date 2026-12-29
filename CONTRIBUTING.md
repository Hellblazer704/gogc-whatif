# Contributing

The most useful report is a prediction that did not match a real run. Open an
issue with the "A prediction was wrong" template.

To work on the code you need Go 1.23 or later.

    go test ./...
    bench/setup.sh                              # builds the benchmark programs, needs npm and Python
    bench/run.sh prometheus /tmp/prometheus 3   # about 8 minutes on an otherwise idle machine

A change to `internal/model` should come with benchmark results from before and
after. The logs of the published benchmark are in `docs/benchmarks`, so most
changes can be checked in a second, without running anything:

    bench/compare.sh docs/benchmarks

If you copy behaviour from the Go runtime, name the function in a comment.
Constants must be the runtime's own, or measured, with the measurement stated.

There are no dependencies outside the standard library. Please keep it so.
