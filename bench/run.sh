#!/usr/bin/env bash
# bench/run.sh PROGRAM OUTDIR [RUNS]: records PROGRAM at its default setting,
# then runs it at others, keeping every log. Run bench/setup.sh first.
#   GOGC_LIST, LIMIT_LIST choose the settings.
set -euo pipefail
export BENCH=${BENCH:-/tmp/gogc-bench}
prog=$1 out=$2 runs=${3:-3} bin=$BENCH/bin
state=$(mktemp -d)
trap 'kill $(jobs -p) 2>/dev/null || true; rm -rf "$state"' EXIT
args=(-quiet -keep "$out" -runs "$runs" -gogc "${GOGC_LIST:-25,50,100,200,400,800}")
[ -n "${LIMIT_LIST:-}" ] && args+=(-limit "$LIMIT_LIST")

# Every run starts from empty state.
fresh() { printf '#!/bin/sh\nrm -rf %s/data\ncd %s\n%s\n' "$state" "$state" "$1" > "$state/run.sh"; chmod +x "$state/run.sh"; }
check() { "$bin/gogc-whatif" validate "${args[@]}" "$@" -- "$state/run.sh"; }

case $prog in
esbuild) fresh "exec $bin/esbuild $BENCH/js/one.js $BENCH/js/two.js --bundle --minify --sourcemap --outdir=$state/data --log-level=error"; check ;;
hugo) fresh "cd $BENCH/site && exec $bin/hugo --quiet --renderToMemory --destination $state/data"; check ;;
staticcheck) fresh "cd $BENCH/src/prometheus && STATICCHECK_CACHE=$state/data exec $bin/staticcheck -checks SA1000 ./tsdb/..."; check ;;
stepsvc) fresh "exec $bin/stepsvc"; check -ready 500ms -load "$bin/loadgen -plan 500:5s,5000:10s,1000:5s,7000:5s http://127.0.0.1:9800/k{n}" ;;
caddy) fresh "exec $bin/caddy run --config $BENCH/Caddyfile"; check -warmup 5s -load "$bin/loadgen -gzip -plan 1500:18s http://127.0.0.1:9700/" ;;
prometheus)
  "$bin/exporter" & sleep 0.5
  fresh "exec $bin/prometheus --config.file=$BENCH/prometheus.yml --storage.tsdb.path=$state/data --web.listen-address=127.0.0.1:9600"
  check -warmup 8s -load "s=\$(date +%s); $bin/loadgen -plan 8:26s \"http://127.0.0.1:9600/api/v1/query_range?query=sum%20by(inst)(rate(demo_requests_total[10s]))&start=\$s&end=\$((s+40))&step=1\"" ;;
etcd)
  fresh "exec $bin/etcd --data-dir $state/data --unsafe-no-fsync --log-level error"
  check -warmup 6s -load "$bin/loadgen -plan 3000:24s -post '{\"key\":\"{b64n}\",\"value\":\"{b64n}\"}' http://127.0.0.1:2379/v3/kv/put" ;;
victoria-metrics)
  body=$(for i in $(seq 40); do printf 'demo_total{path="/api/%s",req="r{n}"} {n}\n' "$i"; done)
  fresh "exec $bin/victoria-metrics -storageDataPath=$state/data -httpListenAddr=127.0.0.1:8428 -loggerLevel=ERROR"
  check -warmup 6s -load "$bin/loadgen -plan 400:24s -post '$body' http://127.0.0.1:8428/api/v1/import/prometheus & $bin/loadgen -plan 10:24s 'http://127.0.0.1:8428/api/v1/query?query=sum(rate(demo_total[1m]))by(path)'; wait" ;;
*) echo "unknown program $prog" >&2; exit 2 ;;
esac
