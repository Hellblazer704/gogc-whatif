"""bench/chart.py COMPARE.json TITLE OUT.svg: predictions as lines, measurements as dots."""
import json
import math
import sys

data, title, out = json.load(open(sys.argv[1])), sys.argv[2], sys.argv[3]
checks = [c for c in data["checks"] if c["measured"]["gomemlimit"] == "off"]
settings = sorted({int(c["measured"]["gogc"]) for c in checks})
recorded = data["recorded"]
MIB = 1 << 20
SURFACE, INK, MUTED, GRID, LINE, DOT = "#ffffff", "#191919", "#666666", "#e6e6e6", "#257de0", "#f47230"
W, H, PW, PH, TOP = 860, 380, 330, 230, 84
s = [f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {W} {H}" font-family="system-ui, sans-serif" font-size="12" role="img">',
     f"<title>{title}</title>", f'<rect width="{W}" height="{H}" fill="{SURFACE}"/>',
     f'<text x="24" y="30" font-size="16" font-weight="600" fill="{INK}">{title}</text>',
     f'<line x1="24" x2="44" y1="50" y2="50" stroke="{LINE}" stroke-width="2"/><text x="50" y="54" fill="{INK}">predicted from one recording at GOGC={recorded["gogc"]}</text>',
     f'<circle cx="360" cy="50" r="4.5" fill="{DOT}"/><text x="370" y="54" fill="{INK}">measured, one dot per run</text>']


def step(top):
    raw = top / 4
    unit = 10 ** math.floor(math.log10(raw))
    return next(m * unit for m in (1, 2, 2.5, 5, 10) if raw <= m * unit)


def panel(x0, name, pick, fmt):
    pred = {int(c["predicted"]["gogc"]): pick(c["predicted"]) for c in checks}
    got = [(int(c["measured"]["gogc"]), pick(c["measured"])) for c in checks]
    top = max(list(pred.values()) + [v for _, v in got])
    st = step(top)
    top = st * math.ceil(top / st)
    lo, hi = math.log(settings[0]), math.log(settings[-1])
    px = lambda g: x0 + 10 + (PW - 20) * (math.log(g) - lo) / (hi - lo)
    py = lambda v: TOP + PH - PH * v / top
    s.append(f'<text x="{x0}" y="{TOP - 10}" font-weight="600" fill="{INK}">{name}</text>')
    v = 0
    while v <= top * 1.001:
        s.append(f'<line x1="{x0}" x2="{x0 + PW}" y1="{py(v):.1f}" y2="{py(v):.1f}" stroke="{GRID}"/>'
                 f'<text x="{x0 - 8}" y="{py(v) + 4:.1f}" text-anchor="end" fill="{MUTED}">{fmt(v)}</text>')
        v += st
    for g in settings:
        s.append(f'<text x="{px(g):.1f}" y="{TOP + PH + 20}" text-anchor="middle" fill="{MUTED}">{g}</text>')
    s.append(f'<text x="{x0 + PW / 2}" y="{TOP + PH + 42}" text-anchor="middle" fill="{MUTED}">GOGC</text>')
    s.append('<path fill="none" stroke="%s" stroke-width="2" stroke-linejoin="round" d="M%s"/>' % (
        LINE, " L".join(f"{px(g):.1f} {py(pred[g]):.1f}" for g in settings)))
    for g, v in got:
        s.append(f'<circle cx="{px(g):.1f}" cy="{py(v):.1f}" r="4.5" fill="{DOT}" stroke="{SURFACE}" stroke-width="1.5"/>')


panel(70, "GC CPU, seconds", lambda r: r["gc_cpu_seconds"], lambda v: f"{v:g}")
panel(500, "Peak memory (RSS), MiB", lambda r: r["peak_rss_bytes"] / MIB, lambda v: f"{v:,.0f}")
s.append("</svg>")
open(out, "w").write("\n".join(s) + "\n")
