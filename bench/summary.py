"""bench/summary.py BINARY DIR: Markdown table of errors for each program in DIR."""
import glob
import gzip
import json
import os
import subprocess
import sys
import tempfile

binary, root = os.path.abspath(sys.argv[1]), sys.argv[2]
rows, spread = [], [0, 0]
for d in sorted(glob.glob(root + "/*/")):
    with tempfile.TemporaryDirectory() as tmp:
        names = []
        for f in sorted(glob.glob(d + "*.gclog.gz")):
            name = os.path.join(tmp, os.path.basename(f)[:-3])
            with gzip.open(f) as src, open(name, "wb") as dst:
                dst.write(src.read())
            if not name.endswith("recording.gclog"):
                names.append(name)
        out = subprocess.run([binary, "compare", "-json", os.path.join(tmp, "recording.gclog"), *names],
                             check=True, capture_output=True, text=True).stdout
    data = json.loads(out)
    for c in data["checks"]:
        p = c["predicted"]
        if not p["thrashing"]:
            spread[1] += 1
            spread[0] += p["gc_cpu_seconds_low"] <= c["measured"]["gc_cpu_seconds"] <= p["gc_cpu_seconds_high"]
    rows.append((os.path.basename(d[:-1]), data["recorded"]["gogc"], len(data["checks"]), data["errors"]))

pct = lambda e, k: f"{100 * e[k]['mean']:.0f}% ({100 * e[k]['worst']:.0f}%)" if k in e else "-"
print("| Program | Recorded at GOGC | Runs | GC CPU | GC CPU, rule of thumb | Peak RSS | Peak RSS, rule of thumb |\n|---|---:|---:|---:|---:|---:|---:|")
for name, gogc, n, e in rows:
    print(f"| {name} | {gogc} | {n} | {pct(e, 'gc_cpu')} | {pct(e, 'gc_cpu_rule_of_thumb')} | {pct(e, 'peak_rss')} | {pct(e, 'peak_rss_rule_of_thumb')} |")
for k in ("gc_cpu", "gc_cpu_rule_of_thumb", "peak_rss", "peak_rss_rule_of_thumb", "heap_at_gc", "heap_at_gc_rule_of_thumb"):
    v = [r[3][k] for r in rows if k in r[3]]
    if v:
        print(f"{k}: mean of programs {100 * sum(x['mean'] for x in v) / len(v):.1f}%, worst run {100 * max(x['worst'] for x in v):.0f}%", file=sys.stderr)
print(f"measured GC CPU inside the predicted range: {spread[0]} of {spread[1]}", file=sys.stderr)
