#!/usr/bin/env bash
# Run from the signed registration harness after all three live reports exist.
set -euo pipefail
provider=$1
case_file="$RV_PAGINATION_FIXTURE/pagination-case.json"
jq -n --slurpfile request storefront-original.request --slurpfile live storefront-original.report \
  --slurpfile case "$case_file" --arg repo "$provider" --arg run "$RV_PAGINATION_PRODUCER" \
  --arg artifact "$RV_PAGINATION_ARTIFACT" --arg caseSHA "$(sha256sum "$case_file" | cut -d' ' -f1)" '
  $case[0] as $c | ($c.live[] | select(.consumer=="storefront-original")) as $p |
  $request[0] | del(.registrationIdentity) | .paginationReplay={
    registrationRevision:$live[0].request.receipt.registrationRevision, consumerSHA256:$p.consumerSHA256,
    baseline:($p.baseline | {providerSHA256,output}), candidate:($p.candidate | {providerSHA256,output}),
    reference:{repository:$repo, producerRun:$run, artifactID:$artifact, bundleSHA256:$c.bundleSHA256,
    caseSHA256:$caseSHA, runnerRevision:$c.runnerRevision}}' > published-request
# M1 fixtures are approved for disclosure by the synthetic consumer owner.
./rv assess --store state --provider "$provider" --target pilot --routes routes --evidence replay-assessment \
  < published-request | tail -n 1 > published-assessment
mkdir -p "$RV_PUBLISHED_DETAIL"
jq -er '.detail | select(contains("newly exposed failure") and contains("Pinned pagination replay artifact"))' \
  published-assessment > "$RV_PUBLISHED_DETAIL/assessment.md"
jq -e '.replay' published-assessment > "$RV_PUBLISHED_DETAIL/pagination-replay.json"
if [[ -n ${RV_PUBLISHED_VIEWS:-} ]]; then
  cp published-assessment "$RV_PUBLISHED_VIEWS"
fi
