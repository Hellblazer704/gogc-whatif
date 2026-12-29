#!/usr/bin/env bash
# Builds the programs the benchmark runs, at pinned versions, into $BENCH/bin.
# None of them belong to this project except stepsvc, loadgen and exporter.
set -euo pipefail
here=$(cd "$(dirname "$0")/.." && pwd)
export BENCH=${BENCH:-/tmp/gogc-bench}
mkdir -p "$BENCH/bin" "$BENCH/src" "$BENCH/www" "$BENCH/js" "$BENCH/site/content/posts" "$BENCH/site/layouts/_default"
export GOBIN=$BENCH/bin

(cd "$here" && go build -o "$GOBIN/" ./bench/loadgen ./bench/exporter ./bench/stepsvc && go build -o "$GOBIN/gogc-whatif" .)
go install github.com/caddyserver/caddy/v2/cmd/caddy@v2.11.9
go install github.com/evanw/esbuild/cmd/esbuild@v0.28.2
go install honnef.co/go/tools/cmd/staticcheck@v0.8.2
go install github.com/gohugoio/hugo@v0.173.2

clone() { [ -d "$BENCH/src/$1" ] || git clone -q --depth 1 -b "$2" "https://github.com/$3" "$BENCH/src/$1"; }
clone prometheus v3.17.0 prometheus/prometheus
clone etcd v3.7.5 etcd-io/etcd
clone VictoriaMetrics v1.159.0 VictoriaMetrics/VictoriaMetrics
go install github.com/restic/restic/cmd/restic@v0.20.0
clone opentelemetry-collector v0.167.0 open-telemetry/opentelemetry-collector
(cd "$BENCH/src/opentelemetry-collector/cmd/otelcorecol" && go build -o "$GOBIN/otelcorecol" .)
(cd "$BENCH/src/prometheus" && go build -o "$GOBIN/prometheus" ./cmd/prometheus)
(cd "$BENCH/src/etcd/server" && go build -o "$GOBIN/etcd" .)
(cd "$BENCH/src/VictoriaMetrics" && go build -tags pure -o "$GOBIN/victoria-metrics" ./app/victoria-metrics)

# Inputs.
(cd "$BENCH/js" && [ -d package ] || (cd "$BENCH/js" && npm pack --silent three@0.188.0 && tar xzf three-0.188.0.tgz))
for f in one two; do
  for i in $(seq 10); do echo "import * as t$i from '$BENCH/js/package/src/Three.js?$i'; globalThis.x$i=t$i;"; done > "$BENCH/js/$f.js"
done
python3 "$here/bench/inputs.py" "$BENCH"
echo "ready in $BENCH"
