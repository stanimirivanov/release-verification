#!/usr/bin/env bash
# Exercise artifact retrieval without GitHub or a running provider.
set -euo pipefail
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export STUB_DIR=$tmp GITHUB_REPOSITORY=example/provider PRODUCER_RUN=12 ARTIFACT_ID=34
SHA256=$(printf 'a%.0s' {1..64})
export SHA256
mkdir -p "$tmp/bin" "$tmp/run-3"
printf 'fixture' > "$tmp/run-3/$SHA256.tar.gz"
printf '{}' > "$tmp/run-3/pagination-case.json"
(cd "$tmp" && zip -q artifact.zip run-3/*)
cat > "$tmp/bin/gh" <<'STUB'
#!/usr/bin/env bash
set -eu
case "$2" in
  */zip) kind=zip ;;
  *) kind=metadata ;;
esac
echo "$kind" >> "$STUB_DIR/calls"
if [[ $MODE == forbidden || $MODE == outage || ! -e "$STUB_DIR/$kind-ok" ]]; then
  touch "$STUB_DIR/$kind-ok"
  echo partial
  echo "gh: HTTP ${STATUS:-503}" >&2
  exit 1
fi
if [[ $kind == zip ]]; then
  cat "$STUB_DIR/artifact.zip"
else
  printf '{"name":"catalog-provider-evidence","expired":false,"workflow_run":{"id":12}}'
fi
STUB
cat > "$tmp/bin/go" <<'STUB'
#!/usr/bin/env bash
cmp "$STUB_DIR/output/$SHA256.tar.gz" "$STUB_DIR/run-3/$SHA256.tar.gz" && touch "$STUB_DIR/replayed"
STUB
printf '#!/bin/sh\nexit 0\n' > "$tmp/bin/sleep"
chmod +x "$tmp/bin/"*
export PATH="$tmp/bin:$PATH"
MODE=recover scripts/consumer-pagination.sh "$tmp/output"
cmp "$tmp/artifact.zip" "$tmp/output/download.zip"
[[ -e $tmp/replayed && $(wc -l < "$tmp/calls") == 4 ]]
for mode in forbidden outage; do
  : > "$tmp/calls"
  rm -f "$tmp/replayed"
  status=403 expected=1
  if [[ $mode == outage ]]; then status=503 expected=4; fi
  if MODE=$mode STATUS=$status scripts/consumer-pagination.sh "$tmp/output"; then exit 1; fi
  [[ ! -e $tmp/replayed && $(wc -l < "$tmp/calls") == "$expected" ]]
  jq -e '.status == "incomplete" and .stage == "artifact retrieval"' "$tmp/output/shared-regression.json" >/dev/null
done

# A reader may see the live finding but lack access to the replay artifact.
live_revision=$(printf 'b%.0s' {1..64})
runner=$(git rev-parse HEAD)
case_sha=$(sha256sum "$tmp/run-3/pagination-case.json" | cut -d' ' -f1)
jq -n --arg bundle "$SHA256" --arg revision "$live_revision" --arg runner "$runner" --arg case "$case_sha" '
  {repository:"example/private",producerRun:"12",artifactID:"34",bundleSHA256:$bundle,caseSHA256:$case,
    runnerRevision:$runner,assessmentRevision:$revision,liveFinding:"newly exposed failure"}
' > "$tmp/reference"
cat > "$tmp/bin/gh" <<'STUB'
#!/usr/bin/env bash
set -eu
case "$2" in
  repos/example/provider/contents/pagination-replay.json?ref=*)
    cat "$STUB_DIR/reference" ;;
  repos/example/private/actions/artifacts/34)
    if [[ $MODE == restricted ]]; then echo 'gh: HTTP 403' >&2; exit 1; fi
    printf '{"name":"catalog-pagination-replay","expired":false,"workflow_run":{"id":12}}' ;;
  repos/example/private/actions/artifacts/34/zip)
    cat "$STUB_DIR/artifact.zip" ;;
  *) exit 2 ;;
esac
STUB
export ASSESSMENT_DETAIL="https://github.com/example/provider/blob/$runner/assessment.md"
if MODE=restricted scripts/consumer-pagination.sh "$tmp/output"; then exit 1; fi
[[ ! -e $tmp/replayed ]]
jq -e --arg rev "$live_revision" '
  .status=="incomplete" and .replayAgreement=="unavailable" and
  .assessmentRevision==$rev and .liveFinding=="newly exposed failure"
' "$tmp/output/shared-regression.json" >/dev/null
MODE=authorized scripts/consumer-pagination.sh "$tmp/output"
[[ -e $tmp/replayed ]]
