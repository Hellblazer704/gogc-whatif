"""Writes the generated benchmark inputs: a Hugo site, a Caddy page, configs."""
import pathlib
import random
import sys

root = pathlib.Path(sys.argv[1])
random.seed(1)
words = "alpha beta gamma delta epsilon server latency memory heap goroutine channel index query".split()

site = root / "site"
(site / "hugo.toml").write_text('baseURL = "http://localhost/"\ntitle = "bench"\n')
page = ("<html><body>{{.Title}}{{.Content}}{{range first 20 .Site.RegularPages}}"
        '<a href="{{.Permalink}}">{{.Title}}</a>{{end}}</body></html>\n')
for name in ("single", "list"):
    (site / "layouts/_default" / f"{name}.html").write_text(page)
for i in range(8000):
    text = f"---\ntitle: Post {i}\ndate: 2026-01-01\ntags: [{random.choice(words)},{random.choice(words)}]\n---\n"
    for _ in range(8):
        text += f"## {random.choice(words)}\n\n" + " ".join(random.choice(words) for _ in range(90))
        text += "\n\n- a\n- **b** `c`\n\n"
    (site / "content/posts" / f"p{i}.md").write_text(text)

(root / "www/index.html").write_text(
    '<html><body>{{range $i,$e := (splitList "," "a,b,c,d,e,f,g,h")}}'
    '<p>{{$e | upper}} {{now | date "2006"}} {{$i}}</p>{{end}}' + "<p>hello world text</p>" * 400 + "</body></html>")
(root / "Caddyfile").write_text(
    "{\n admin off\n}\nhttp://127.0.0.1:9700 {\n root * %s/www\n encode gzip\n templates\n file_server\n}\n" % root)
jobs = "\n".join(
    f"  - job_name: j{i}\n    static_configs: [{{targets: ['127.0.0.1:9900'], labels: {{inst: 'i{i}'}}}}]" for i in range(60))
(root / "prometheus.yml").write_text("global: {scrape_interval: 1s}\nscrape_configs:\n" + jobs + "\n")
