# What went wrong on the way

The first version of the model was the formula from the Go GC guide applied to each recorded cycle. It reproduced its own
recording almost perfectly: 648 collections replayed against 638 real ones, GC CPU within 1%. That says nothing. A replay at
the recorded setting only shows that the bookkeeping adds up.

The real test was staticcheck, recorded at `GOGC=50` and predicted at 200. The prediction was 6.7 seconds of GC CPU. The real
run took 3.2. The rule of thumb said 5.2, so a replay of every cycle had lost to a division.

## The live heap was not the live heap

The logs showed why. The average live heap, as the runtime reports it, was 35 MiB at `GOGC=50`, 45 at 100, 62 at 200 and 66 at 400.
The program was the same. What changed was how much it could allocate *while a collection was running*: 5, 13, 26 and 28 MiB.
The collector keeps all of that without checking whether it is needed. Subtract it, and the live heap is 29, 32, 36 and 38 MiB.

The cost of a collection confirmed it. Per MiB of reported live heap it fell from 0.95 to 0.55 ms as `GOGC` rose, which
made no sense. Per MiB without the floating garbage it stayed between 0.96 and 1.12 ms.

So a recording has to be corrected for the setting it was made at. That needs to know how much *would* have been allocated
during marking at another setting, and at `GOGC=50` the runtime had been holding allocation back with assists. Undoing that
uses the runtime's own cons/mark ratio. The error at 200 went from 110% to 33%, and at 100 from 51% to 4%.

## The constant that worked until it met etcd

Caddy at `GOGC=25` was off by 50%. It appeared to allocate 452 MiB a second there, and 175 at 800, for the same requests. Every
collection costs some heap by itself: partly used spans count in full, and `sync.Pool`s are emptied. At four cores
this came to about 1.4 MiB per collection in both Caddy and staticcheck, so it became a constant, and Caddy's
mean error fell from 18% to 6%.

Then came etcd, which the model had never seen. Its memory predictions were within 1% on average. Its GC CPU was 24% off on average, and 65%
at worst, while the rule of thumb managed 7%. In etcd the same effect is 0.6 MiB, less than half.

Nothing in a single recording says which it will be. Tuning the constant to make the average look best would only
have hidden that. Now the replays spread over the whole range that was seen, Caddy is back to
13%, etcd is at 14%, and the README says that the rule of thumb is better for etcd.

After that change the model was left alone, and two new programs were run for the first time: restic (12%) and the OpenTelemetry Collector (10%).

## The wrong process

staticcheck's memory predictions were suddenly 43% too high. The recorder had watched the largest process in the tree. On that run Go's
build cache was cold, staticcheck had started the compiler, and the compiler was larger. The recorder now follows the process that uses the most CPU.

## The setting that was not set

The first Prometheus recording was labelled `GOGC=100` because the variable was not set. Every goal in the log was too low for
that. Solving the goal formula for `GOGC` gave 75, and Prometheus's source confirms it sets that itself. The same
check has since found 50 in restic and 30 in VictoriaMetrics.
