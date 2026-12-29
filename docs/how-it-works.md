# How it works

This is a walk through the design, in the order the data flows. File names point at the
code to read alongside.

## 1. What the log gives us (`internal/trace`)

`GODEBUG=gctrace=1` makes the Go runtime print one line for each collection:

    gc 30 @12.375s 0%: 0.20+20+0.075 ms clock, 0.83+6.2/19/18+0.30 ms cpu, 149->152->98 MB, 160 MB goal, ...

That is when it started, the CPU it took (pauses, assists, dedicated workers, idle workers),
the heap when marking began and ended, what survived, and the size the collector was aiming
for. Sizes are rounded down to a MiB, which is useless for a program with a 5 MiB heap.

`gcpacertrace=1` prints the pacer's inputs in bytes, one line earlier. The parser joins the
two. The live heap is still missing from it, but the *next* goal was computed from it:

    goal = live + (live + stacks + globals) * GOGC / 100

so it can be solved for. The same equation, read the other way, gives the GOGC that was
really in force. That matters, because programs override it: Prometheus runs at 75 whatever
you assumed, and esbuild turns the collector off for single builds.

## 2. The clock is bytes, not seconds (`internal/model`)

A different GOGC changes when collections happen, and in a batch job also how long the whole
run takes. What stays the same is the work, and so the bytes it allocates. The model turns
the recording into functions of *bytes allocated so far*: how much is live, how much one
collection costs, what time it was. A replay then walks along that axis:

1. From the live heap, compute the goal and the trigger as `runtime/mgcpacer.go` does.
2. Move forward until the heap reaches the trigger.
3. Charge the cost of a collection at that point, and add what gets allocated during marking.
4. Repeat with the live heap at the new point.

Load that changes during the recording needs no special case. It is already in the functions.

## 3. Things that broke the first version

The obvious model stops there. On staticcheck, recorded at GOGC=50, it was **110% too high**
at GOGC=200. Three effects were missing.

**Objects allocated during marking survive.** The collector treats them as live without
looking. In a program that allocates fast this floating garbage is a large part of the "live"
heap in the log: 26 of 62 MiB for staticcheck at GOGC=200, and 5 of 35 MiB at GOGC=50. So the
live heap in the log *depends on the setting it was recorded at*. The model subtracts
what was allocated during marking, and adds back what the new setting would let through.

**Assists hide demand.** Near the goal, the runtime makes allocating goroutines do marking
work. This slows allocation and shortens the collection, so a recording at a low GOGC
understates how much floating garbage a high GOGC gets. The runtime itself assumes that bytes
allocated per second of program CPU, over bytes marked per second of GC CPU, is a constant
(cons/mark). Using the same assumption, the CPU split in the log says how much would have been
allocated with nobody helping: `unhindered` in `model.go`.

**A collection makes the heap count grow by itself.** After each collection every P starts
over with fresh spans, which count in full as soon as they are handed out, and `sync.Pool`s
are emptied. Caddy "allocated" 2.6 times as many bytes at GOGC=25 as at GOGC=800 for the same
requests. The size of this cannot be read from one recording, and it differs between programs
(0.16 MiB per core in etcd, 0.34 in staticcheck). So the replays described next each assume a
different value, from none to 0.35. It is the weakest part of the model, and matters when
collections are only a few MiB apart.

## 4. Luck, and the range

Whether a program ends just before or just after its last big collection is luck. A single
replay would report that luck as fact. So each setting is replayed nine times with goals up
to 8% lower and higher. The answer is the average, and the range is shown next to it.

## 5. Memory

`gogc-whatif record` samples the resident set of the process. The part that is not heap at
the recorded peak (stacks, runtime structures, partly filled spans, the binary itself) is
taken as constant, and the predicted peak heap is added to it.

The memory limit is the runtime's rule read backwards: the limit, less everything that is not
heap, less 3% headroom, is the goal. When that is below the live heap, the collector has no
room and runs back to back. The runtime then caps it at half of the CPU and *lets the heap grow
past the limit*. The prediction for such a setting is the word "thrashing", because a number
would be wrong.

## 6. Checking (`validate`, `compare`)

`validate` records once, predicts, and then runs the program again at each setting. `compare`
does the same with logs you already have, such as from a canary. Both also print what the rule
of thumb would have said: GC CPU goes with 1/GOGC, and heap with 1 + GOGC/100. A model that
cannot beat that is not worth having, and the README says where this one does not.

## Questions worth being able to answer

- *Why not simulate time?* Because a collector that takes more CPU makes a batch job take
  longer, and then every rate in the recording is wrong. Bytes allocated do not change.
- *Why is GC CPU roughly proportional to 1/GOGC?* The cost of a cycle depends on what is live,
  not on what is garbage. Double the garbage allowed between cycles and there are half as many.
- *Why can a memory limit increase memory use?* See section 5: once the limiter steps in, the
  heap grows unchecked until the collector catches up.
- *Why not predict latency?* GC hurts latency through assists, pauses and lost cores at the wrong
  moment, and none of that is in a per-cycle summary. The tool does not pretend to know.
