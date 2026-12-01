#!/usr/bin/env bash
set -euo pipefail
fixture=${1:?supply published case directory}
out=${2:?supply controls directory}
sha=$(jq -er .bundleSHA256 "$fixture/pagination-case.json")
mkdir -p "$out"
control_dir="$(cd "$out" && pwd)"
# Crash the final consumer so the command can retain earlier completed pairs.
awk '{
  print
  if ($0 == "func main() {") print "if variant == \"storefront-corrected\" { os.Exit(23) }"
}' cmd/catalog-client/main.go > "$control_dir/crashed-client.go"
jq -n --arg source "$(pwd -P)/cmd/catalog-client/main.go" --arg crash "$control_dir/crashed-client.go" \
  '{Replace:{($source):$crash}}' > "$control_dir/crash-overlay.json"
for control in fresh-crash retried-crash; do
  dir="$out/$control"
  mkdir "$dir"
  if [[ $control == retried-crash ]]; then
    cp "$fixture"/{consumer-reduction.json,pagination-case.json,summary.md} "$dir/"
    if [[ -f $fixture/shared-regression.json ]]; then
      cp "$fixture/shared-regression.json" "$dir/"
    fi
  fi
  if GOFLAGS="${GOFLAGS:-} \"-overlay=$control_dir/crash-overlay.json\"" go run ./cmd/rv compare --out "$dir" > "$dir/compare.log" 2>&1; then
    echo "unexpected success: $control" >&2
    exit 1
  fi
  jq -e '
    .status=="incomplete" and .stage=="live consumer" and
    .live[0].finding=="newly exposed failure" and
    .live[1].candidate.output.itemIDs==["B"] and
    .live[2].baseline.output==null and
    (.live[2].baseline.executionError | contains("exit status 23"))
  ' "$dir/consumer-reduction.json" >/dev/null
  test ! -e "$dir/pagination-case.json"
  test ! -e "$dir/summary.md"
  test ! -e "$dir/shared-regression.json"
done
if [[ -n ${3:-} ]]; then
  RV_ASSESSMENT_REVISION=$(jq -er .assessmentRevision "$3")
  RV_LIVE_FINDING=$(jq -er .liveFinding "$3")
  export RV_ASSESSMENT_REVISION RV_LIVE_FINDING
fi
for control in missing-result wrong-digest broken-import replay-disagreement schema-error schema-missing-items baseline-failure; do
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
    broken-import|schema-error|schema-missing-items|baseline-failure)
      # Use the historical manifest to feed deliberately modified HAR to Microcks.
      # The current manifest rejects any HAR that does not derive from its capture.
      mkdir "$dir/members"
      tar -xzf "$bundle" -C "$dir/members"
      case "$control" in
        broken-import) echo 'invalid HAR' > "$dir/members/candidate.har" ;;
        schema-error|schema-missing-items)
          jq --arg control "$control" '.log.entries[1].response |= (
            .content.text |= (fromjson | if $control=="schema-error" then .nextCursor=null else del(.items) end | tojson) |
            .bodySize=(.content.text | length) | .content.size=.bodySize
          )' \
            "$dir/members/candidate.har" > "$dir/modified.har"
          mv "$dir/modified.har" "$dir/members/candidate.har"
          ;;
        baseline-failure)
          jq '.log.entries[0].response |= (
            .content.text |= (fromjson | .items=[] | tojson) |
            .bodySize=(.content.text | length) | .content.size=.bodySize
          )' \
            "$dir/members/baseline.har" > "$dir/modified.har"
          mv "$dir/modified.har" "$dir/members/baseline.har"
          jq '.live |= map(.baseline.output.itemIDs=[] |
            .finding=(if .consumer=="storefront-original" then "baseline failure" else "recovered" end))' \
            "$fixture/pagination-case.json" > "$dir/pagination-case.json"
          ;;
      esac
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
      jq --arg sha "$expected" '.bundleSHA256=$sha' "$dir/pagination-case.json" > "$dir/case.json"
      mv "$dir/case.json" "$dir/pagination-case.json"
      ;;
  esac
  if go run ./cmd/rv replay --bundle "$dir/fixture.tar.gz" --sha256 "$expected" --out "$dir" > "$dir/replay.log" 2>&1; then
    if [[ $control == baseline-failure ]]; then
      jq -e '.status=="verified" and any(.findings[];
        .consumer=="storefront-original" and .finding=="baseline failure"
        and .liveFinding=="baseline failure" and .reproduction.candidate=="agreed"
      )' "$dir/shared-regression.json" >/dev/null
      continue
    fi
    echo "unexpected success: $control" >&2
    exit 1
  fi
  if [[ $control == baseline-failure ]]; then
    cat "$dir/replay.log" >&2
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
    broken-import)
      grep -q 'import candidate.har:' "$dir/replay.log"
      jq -e '
        .stage=="microcks import" and
        any(.replay.failures[]; .variant=="candidate" and .stage=="microcks import" and .artifact=="candidate.har") and
        ([.replay.cells[] | select(.simulatedProvider=="baseline" and .agreesWithLive)] | length)==3
      ' "$dir/shared-regression.json" >/dev/null
      ;;
    schema-error|schema-missing-items)
      jq -e --arg control "$control" '
        .stage=="replay schema" and .replayAgreement=="unavailable" and
        any(.replay.schemaDiagnostics[]; .variant=="candidate" and .page==2 and .cursor=="page-1") and
        any(.findings[]; .consumer=="storefront-original" and .liveFinding=="newly exposed failure" and
          .finding=="newly exposed failure" and .reproduction.baseline=="agreed" and .reproduction.candidate=="agreed") and
        all(.findings[] | select(.consumer!="storefront-original");
          .finding=="incomplete" and .reproduction.baseline=="agreed" and .reproduction.candidate=="incomplete") and
        ([.replay.cells[] | select(.simulatedProvider=="candidate")] | length)==3 and
        any(.replay.cells[]; .simulatedProvider=="candidate" and .consumer=="storefront-original" and
          .agreesWithLive and .assertionOutcome=="failed" and .output=={itemIDs:[], requestedCursors:[""]}) and
        all(.replay.cells[] | select(.simulatedProvider=="candidate" and .consumer!="storefront-original");
          (.agreesWithLive | not) and
          (if $control=="schema-error" then
            .assertionOutcome=="passed" and .output=={itemIDs:["B"], requestedCursors:["","page-1"]}
          else
            .assertionOutcome=="interrupted" and .output==null and (.error | length)>0
          end))
      ' "$dir/shared-regression.json" >/dev/null
      ;;
  esac
done
