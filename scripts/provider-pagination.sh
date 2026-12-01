#!/usr/bin/env bash
set -euo pipefail
out=${1:?supply a new evidence directory}
mkdir -p "$out"
# Keep independent runs so an intermittent outcome cannot be overwritten.
for attempt in 1 2 3; do
  dir="$out/run-$attempt"
  mkdir "$dir"
  RV_REPLAY_DOWNLOAD_DIR="evidence/run-$attempt" go run ./cmd/rv compare --out "$dir"
done
# Replay the final published case through the same command as consumer CI.
dir="$out/run-3"
sha=$(jq -er .bundleSHA256 "$dir/pagination-case.json")
go run ./cmd/rv replay --bundle "$dir/$sha.tar.gz" --sha256 "$sha" --out "$dir"
