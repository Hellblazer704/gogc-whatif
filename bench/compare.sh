#!/usr/bin/env bash
# bench/compare.sh DIR: checks the current model against logs already recorded.
# DIR has one directory for each program, with recording.gclog.gz and the runs.
set -euo pipefail
cd "$(dirname "$0")/.."
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
go build -o "$tmp/gogc-whatif" .
for d in "$1"/*/; do
  name=$(basename "$d")
  mkdir -p "$tmp/$name"
  for f in "$d"*.gclog*; do
    case $f in
    *.gz) gzip -dc "$f" > "$tmp/$name/$(basename "$f" .gz)" ;;
    *) cp "$f" "$tmp/$name/" ;;
    esac
  done
  echo "== $name"
  "$tmp/gogc-whatif" compare ${JSON:+-json} "$tmp/$name/recording.gclog" $(ls -v "$tmp/$name"/gogc-*.gclog)
  echo
done
