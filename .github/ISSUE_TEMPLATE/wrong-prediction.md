---
name: A prediction was wrong
about: The predicted GC CPU or memory did not match a real run
---

**Output of `gogc-whatif compare recording.gclog other.gclog`:**

**What the program does, in a sentence** (service or batch job, steady or changing load):

**Go version the program was built with, GOMAXPROCS, and any CPU limit:**

The two logs help most of all. They hold heap sizes and timings, no program data. Attach them if you can.
