#!/usr/bin/env bash
set -euo pipefail
fixture=${1:?supply published case directory}
out=${2:?supply controls directory}
sha=$(jq -er .bundleSHA256 "$fixture/pagination-case.json")
mkdir -p "$out"
if [[ -n ${3:-} ]]; then
  RV_ASSESSMENT_REVISION=$(jq -er .assessmentRevision "$3")
  RV_LIVE_FINDING=$(jq -er .liveFinding "$3")
  export RV_ASSESSMENT_REVISION RV_LIVE_FINDING
fi
for control in missing-result wrong-digest broken-import replay-disagreement; do
  dir="$out/$control"
  mkdir "$dir"
  cp "$fixture/pagination-case.json" "$dir/"
  bundle="$fixture/$sha.tar.gz"
  expected=$sha
  case "$control" in
    missing-result)
      jq 'del(.live[0].candidate.output)' "$fixture/pagination-case.json" > "$dir/pagination-case.json"
      cp "$bundle" "$dir/fixture.tar.gz"
      ;;
    replay-disagreement)
      jq '.live[] |= if .consumer=="storefront-original" then .baseline.output.requestedCursors+=["C"] else . end'         "$fixture/pagination-case.json" > "$dir/pagination-case.json"
      cp "$bundle" "$dir/fixture.tar.gz"
      ;;
    wrong-digest)
      expected=$(printf '%064d' 0)
      cp "$bundle" "$dir/fixture.tar.gz"
      ;;
    broken-import)
      # V2 rejects a non-derived HAR before import. Use the supported historical
      # manifest shape to reach Microcks and exercise its import failure path.
      mkdir "$dir/members"
      tar -xzf "$bundle" -C "$dir/members"
      echo 'invalid HAR' > "$dir/members/candidate.har"
      members=(catalog.openapi.yaml replay-metadata.yaml baseline.har candidate.har manifest.json)
      if [[ $(jq -er .version "$dir/members/manifest.json") == 2 ]]; then
        jq '.version = 1 | .sources[] |= (
          .origin = ("live reference client / " + .variant + ".json") |
          del(.harSHA256, .capture, .captureSHA256)
        )' "$dir/members/manifest.json" > "$dir/manifest.json"
        mv "$dir/manifest.json" "$dir/members/manifest.json"
      fi
      tar -czf "$dir/fixture.tar.gz" -C "$dir/members" "${members[@]}"
      expected=$(sha256sum "$dir/fixture.tar.gz" | cut -d' ' -f1)
      jq --arg sha "$expected" '.bundleSHA256=$sha' "$fixture/pagination-case.json" > "$dir/pagination-case.json"
      ;;
  esac
  if go run ./cmd/rv replay --bundle "$dir/fixture.tar.gz" --sha256 "$expected" --out "$dir" > "$dir/replay.log" 2>&1; then
    echo "unexpected success: $control" >&2
    exit 1
  fi
  jq -e '.status=="incomplete"' "$dir/shared-regression.json" >/dev/null
  if [[ -n ${3:-} ]]; then
    jq -e --arg revision "$RV_ASSESSMENT_REVISION" --arg finding "$RV_LIVE_FINDING" '
      .liveFinding==$finding and .assessmentRevision==$revision and .providerConformance=="not evaluated"
    ' "$dir/shared-regression.json" >/dev/null
  fi
  case "$control" in
    missing-result) jq -e '.findings[]|select(.consumer=="storefront-original" and .finding=="incomplete")' "$dir/shared-regression.json" >/dev/null ;;
    wrong-digest) grep -q 'bundle digest mismatch' "$dir/replay.log" ;;
    replay-disagreement) jq -e '.replayAgreement=="disagreed"' "$dir/shared-regression.json" >/dev/null ;;
    broken-import) grep -q 'import candidate.har:' "$dir/replay.log" ;;
  esac
done
