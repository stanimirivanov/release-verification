#!/usr/bin/env bash
set -euo pipefail
out=${1:?supply an output directory}
mkdir -p "$out"
# Keep an incomplete verdict even if the artifact cannot be fetched.
echo '{"status":"incomplete","stage":"artifact retrieval"}' > "$out/shared-regression.json"
[[ $PRODUCER_RUN =~ ^[0-9]+$ && $ARTIFACT_ID =~ ^[0-9]+$ && $SHA256 =~ ^[a-f0-9]{64}$ ]]
api="repos/$GITHUB_REPOSITORY/actions/artifacts/$ARTIFACT_ID"
gh api "$api" | jq -e --arg run "$PRODUCER_RUN" \
  '.name == "catalog-provider-evidence" and (.expired | not) and (.workflow_run.id | tostring) == $run' >/dev/null
gh api "$api/zip" > "$out/download.zip"
# Extract only the two known members required for offline replay.
for file in pagination-case.json "$SHA256.tar.gz"; do
  unzip -p "$out/download.zip" "run-3/$file" > "$out/$file"
done
go run ./cmd/rv replay --bundle "$out/$SHA256.tar.gz" --sha256 "$SHA256" --out "$out"
