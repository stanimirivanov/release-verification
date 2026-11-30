#!/usr/bin/env bash
set -euo pipefail
out=${1:?supply an output directory}
mkdir -p "$out"
# Keep an incomplete verdict even if the artifact cannot be fetched.
echo '{"status":"incomplete","stage":"artifact retrieval"}' > "$out/shared-regression.json"
[[ $PRODUCER_RUN =~ ^[0-9]+$ && $ARTIFACT_ID =~ ^[0-9]+$ && $SHA256 =~ ^[a-f0-9]{64}$ ]]
api="repos/$GITHUB_REPOSITORY/actions/artifacts/$ARTIFACT_ID"
# Retry read-only artifact requests on transient server errors. Start each
# attempt with a fresh file so a partial response cannot contaminate the next.
fetch_artifact() {
  local endpoint=$1 destination=$2 attempt error
  for attempt in 1 2 3 4; do
    if error=$(gh api "$endpoint" 2>&1 > "$destination"); then
      return 0
    fi
    printf '%s\n' "$error" >&2
    if [[ $attempt == 4 || ! $error =~ HTTP[[:space:]]+(500|502|503|504)([^0-9]|$) ]]; then
      return 1
    fi
    sleep "$((1 << (attempt - 1)))"
  done
}

fetch_artifact "$api" "$out/artifact-metadata.json"
jq -e --arg run "$PRODUCER_RUN" \
  '.name == "catalog-provider-evidence" and (.expired | not) and (.workflow_run.id | tostring) == $run' "$out/artifact-metadata.json" >/dev/null
fetch_artifact "$api/zip" "$out/download.zip"
# Extract only the two known members required for offline replay.
for file in pagination-case.json "$SHA256.tar.gz"; do
  unzip -p "$out/download.zip" "run-3/$file" > "$out/$file"
done
go run ./cmd/rv replay --bundle "$out/$SHA256.tar.gz" --sha256 "$SHA256" --out "$out"
